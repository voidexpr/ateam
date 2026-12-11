package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// keptVM is a confined VM that runs, with a clock the test moves: each
// sleep of the keeper is one step of the script.
func keptVM(t *testing.T) (*Machines, *fakeLima, *[]time.Duration) {
	t.Helper()
	lima, fake := newFakeLima(t, map[string]string{"ref": "Stopped"})
	fake.shell = goodGuest
	m, _ := confined(t, lima)
	var keepers []time.Duration
	m.startKeeper = func(_ string, idle time.Duration, _ *os.File) (int, error) {
		keepers = append(keepers, idle)
		return os.Getpid(), nil
	}
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build", From: "ref"}}); err != nil {
		t.Fatal(err)
	}
	return m, fake, &keepers
}

// run runs a keeper whose every look is a minute later; step is called
// before each look with its number, and the keeper is ended after max.
func runKeeper(t *testing.T, m *Machines, idle time.Duration, max int, step func(i int)) int {
	t.Helper()
	now := time.Unix(1_800_000_000, 0)
	looks := 0
	k := &Keeper{M: m, Name: "build", Idle: idle, Tick: time.Minute,
		now: func() time.Time { return now },
		sleep: func(context.Context, time.Duration) error {
			if looks == max {
				return errors.New("the test ends the keeper")
			}
			looks++
			now = now.Add(time.Minute)
			if step != nil {
				step(looks)
			}
			return nil
		}}
	if err := k.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	return looks
}

func TestKeeperStopsAnUnusedVM(t *testing.T) {
	m, fake, _ := keptVM(t)
	if looks := runKeeper(t, m, 5*time.Minute, 20, nil); looks != 5 || fake.vms["build"] != "Stopped" {
		t.Errorf("stopped after %d looks, VM %s", looks, fake.vms["build"])
	}
}

// A lease of a process that runs keeps the VM; once it is gone the wait
// starts.
func TestKeeperAndLeases(t *testing.T) {
	m, fake, _ := keptVM(t)
	holder := true
	m.processAlive = func(pid int) bool { return pid == 4242 && holder }
	if err := m.Lease("build", 4242); err != nil {
		t.Fatal(err)
	}
	if err := m.Lease("build", 4243); err != nil { // of a process that is gone
		t.Fatal(err)
	}
	looks := runKeeper(t, m, 3*time.Minute, 30, func(i int) {
		if i == 10 {
			holder = false
		}
		if i < 10 && fake.vms["build"] != "Running" {
			t.Fatalf("stopped at look %d under a lease", i)
		}
	})
	// Used up to look 9; unused from look 10, stopped three minutes on.
	if looks != 12 || fake.vms["build"] != "Stopped" {
		t.Errorf("stopped after %d looks, VM %s", looks, fake.vms["build"])
	}
	if entries, _ := os.ReadDir(m.leaseDir("build")); len(entries) != 0 {
		t.Errorf("leases of processes that are gone were kept: %v", entries)
	}
}

// A request the proxy let through is a use; one it blocked is not.
func TestKeeperAndRequests(t *testing.T) {
	m, fake, _ := keptVM(t)
	log := filepath.Join(LogDir(m.dir("build")), "network.jsonl")
	add := func(line string) {
		f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(line + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	add(`{"time":"t","vm":"build","event":"tunnel","host":"before.example","port":443}`)
	looks := runKeeper(t, m, 3*time.Minute, 30, func(i int) {
		switch i {
		case 2:
			add(`{"time":"t","vm":"build","event":"tunnel","host":"example.com","port":443}`)
		case 3, 4, 5, 6:
			add(`{"time":"t","vm":"build","event":"blocked","host":"api.snapcraft.io","port":443}`)
		}
	})
	// Used at look 2, then only refused requests: stopped at look 5.
	if looks != 5 || fake.vms["build"] != "Stopped" {
		t.Errorf("stopped after %d looks, VM %s", looks, fake.vms["build"])
	}
}

// A VM stopped by someone else, or started again, is no longer this
// keeper's.
func TestKeeperLeaves(t *testing.T) {
	m, fake, _ := keptVM(t)
	looks := runKeeper(t, m, time.Hour, 30, func(i int) {
		if i == 3 {
			if err := m.Stop(t.Context(), "build"); err != nil {
				t.Fatal(err)
			}
		}
	})
	if looks != 3 || len(fake.called("stop")) != 1 {
		t.Errorf("left after %d looks, stops: %v", looks, fake.called("stop"))
	}
	if err := (&Keeper{M: m, Name: "build", Idle: time.Hour}).Run(t.Context()); err == nil {
		t.Error("a keeper started for a VM that does not run")
	}
}

// Keep starts a keeper in place of the last; a VM started again by
// another way than a launch is kept as before; never is no keeper.
func TestKeep(t *testing.T) {
	m, _, keepers := keptVM(t)
	if len(*keepers) != 0 {
		t.Fatalf("a VM with no idle stop got a keeper: %v", *keepers)
	}
	if err := m.Keep("build", 30*time.Minute, true); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.dir("build"), "keeper.pid")); err == nil {
		t.Error("the keeper's record outlives the VM's stop")
	}
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err != nil {
		t.Fatal(err)
	}
	if len(*keepers) != 2 || (*keepers)[1] != 30*time.Minute {
		t.Errorf("keepers: %v", *keepers)
	}
	if err := m.Keep("build", 0, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(t.Context(), "build"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(t.Context(), RunSpec{UpSpec: UpSpec{Name: "build"}}); err != nil {
		t.Fatal(err)
	}
	if len(*keepers) != 2 {
		t.Errorf("a VM kept for ever got a keeper: %v", *keepers)
	}
}

// Other mounts for a VM: stopped, its config changed, left stopped. Not
// counted as another user: the process that asks.
func TestSetMountsAndOtherUsers(t *testing.T) {
	m, fake, _ := keptVM(t)
	m.processAlive = func(pid int) bool { return pid == 10 || pid == 11 }
	for _, pid := range []int{10, 11, 12} { // 12 is gone
		if err := m.Lease("build", pid); err != nil {
			t.Fatal(err)
		}
	}
	if n := m.OtherUsers("build", 10); n != 1 {
		t.Errorf("other users than 10: %d", n)
	}
	fake.calls = nil
	if err := m.SetMounts(t.Context(), "build", []Mount{{Path: "/w/a", Writable: true}, {Path: "/w/tools"}}); err != nil {
		t.Fatal(err)
	}
	if fake.vms["build"] != "Stopped" {
		t.Errorf("the VM is %s", fake.vms["build"])
	}
	if edit := fake.called("edit"); len(edit) != 1 || edit[0] != "edit --tty=false --mount-only /w/a:w --mount-only /w/tools build" {
		t.Errorf("edit: %v", edit)
	}
	if err := m.SetMounts(t.Context(), "build", nil); err != nil {
		t.Fatal(err)
	}
	if edit := fake.called("edit"); edit[len(edit)-1] != "edit --tty=false --mount-none build" {
		t.Errorf("no mount: %v", edit)
	}
}
