# Directory layout: what stays in the project, what moves out of reach

Status: discussed 2026-12-13, nothing built. A summary of the discussion and
of the direction proposed.

Related:
[feature_outside_command_from_vm_and_identity_approaches.md](feature_outside_command_from_vm_and_identity_approaches.md),
[VM_DOCKER_PROXY_DESIGN.md](../VM_DOCKER_PROXY_DESIGN.md),
[ISOLATION.md](../ISOLATION.md), [DEV.md](../DEV.md) (the on-disk layout
of today).

## 1. The problem

- Today all of a project's ateam state is in `MYPROJECT/.ateam/`: prompts,
  configuration, logs, `state.sqlite`, `shared/`, `runtime/`.
- This is convenient: a project moves as one folder, and a problem is
  debugged from one place.
- A sandbox can include and exclude single folders and files. A VM mount
  cannot: mounting `MYPROJECT` gives the VM all of `.ateam/`, to read and to
  write.
- The context: giving a VM to the coding agent that works on `MYPROJECT`.
  With today's layout that agent gains rights by having a VM: it can read
  the other agents' private files, change the prompts, change the
  configuration that confines it, and change the logs and the database.

## 2. What is in `.ateam/`, and what each part needs

| Part | Version controlled | Agent in a VM | Notes |
|---|---|---|---|
| `prompts/` (custom) | Yes | Mostly not needed. Needed, and to be trusted, if agents start other agents | Belongs with the project |
| `ateam.hcl` | Yes | Must not decide its own confinement | The hardest case: versioned with the project, and may hold security settings |
| `shared/` | No | Read and write | Reports and artifacts one agent leaves for another |
| `runtime/` | No | Its own only | Private to each agent. A sandbox enforces it; a crude mount does not |
| Logs, `state.sqlite`, broker state, secrets | No | None | ateam's own |

Security settings are typically in `../MYPROJECT_sandbox.hcl` already,
outside the project. `ateam.hcl` can hold some too.

## 3. Approaches considered

| Approach | Verdict |
|---|---|
| Do nothing | An agent with a VM has more rights than one without. This is what is to be fixed |
| `.ateam` is a symlink to `../.MYPROJECT.ateam` | Hides everything, `shared/` and prompts included. Not a boundary by itself (section 4) |
| Symlinks per part | Someone has to decide what to link, for each project |
| All state outside, parts "brought in" for projects that need them | Too much to think about for a user |
| A minimal `.ateam/` or a single `.ateam.hcl` that points to folders for prompts and `shared/` | Same |
| `.ateam/` holds only `shared/` and `prompts/`; configuration can name more prompts out of reach and another place for `shared/` | The base of the proposal (section 6) |

## 4. A symlink is not a boundary

- The symlink is inside the mounted, writable project. An agent in the VM
  can replace it with a real `.ateam/` folder of its own.
- At the next run, ateam on the host would read configuration and state
  that the agent made.
- So where a project's state is must be recorded **outside** the project:
  in the org directory, by project. A symlink can exist for the owner's
  convenience; ateam checks it against that record and does not follow it
  on trust.
- git stores a symlink as a link: prompts and configuration behind it are
  no longer versioned with the project.

## 5. The rule

**Nothing that decides how a launch is confined is read from a place that
launch can write.**

Hiding files matters less than this. A prompt or a setting the agent can
read is a small matter; one it can write and that ateam then obeys is the
escalation.

## 6. Direction proposed

### 6.1 Layout

In the project, version controlled:

```
MYPROJECT/
  .ateam/
    ateam.hcl
    prompts/
    shared/        (ignored by git)
```

Outside the project, never mounted in a VM:

```
state.sqlite, logs, runtime/, broker state, secrets, approvals
```

- Where "outside" is: beside the project (`../.MYPROJECT.ateam/`) or under
  the org directory by project. To decide (section 8).
- ateam finds it from its own record, not from anything in the project.

### 6.2 `runtime/`

- Each launch gets its own runtime folder mounted in its VM, at a fixed
  path, and no other.
- Mounting by inclusion gives the privacy a crude mount cannot give by
  exclusion.

### 6.3 `shared/`

- Mounted, writable.
- What an agent finds there was written by another agent: input not to be
  trusted, as today.
- The configuration may name another place for it.

### 6.4 Configuration and prompts

They stay in the project. The owner does not choose locations.

Approval of the security parts (as `direnv allow` does):

- ateam records, outside the project, a hash of the version the owner
  approved.
- When a security part of `ateam.hcl` changes (profiles, sandbox rules,
  outside commands, `vm` blocks), ateam refuses, or keeps the approved
  version, until the owner approves again.
- A change to anything else in `ateam.hcl` needs no approval.

Prompts:

- The same check only for a launch that has more rights than the agent
  that could have edited its prompt.
- Otherwise the review of the git diff is enough: a prompt is project
  content, like code.
- The configuration may name more prompt folders out of the project, for
  prompts that must be out of reach. Those are not versioned with the
  project.

A simpler alternative for the configuration, without an approval step:

- What is in the project can only narrow. Anything that widens comes from
  the file outside (`../MYPROJECT_sandbox.hcl`).
- Less flexible: a project cannot carry its own profile.

## 7. Costs

- A project is no longer one folder. A command is needed to bundle a
  project's state (to debug, to hand over) and to move a project.
- A migration for the projects that exist (DEV.md, legacy migration).
- The approval is one more thing for the owner to do. It comes up only
  when a security setting changes.
- Sandboxed launches work with today's layout. The same layout for
  sandboxes and VMs is simpler, and fewer rules of exclusion are needed.

## 8. Open questions

- Where the outside state goes: beside the project, or under the org
  directory. Beside it is easy to find and moves with the parent folder;
  under the org directory there is nothing to see next to the project.
- Refuse, or run with the approved version, when the configuration
  changed? Running with an older version than the file shows can surprise.
- Which blocks of `ateam.hcl` count as security settings: a list in the
  code, or everything but a list of harmless ones?
- Is the approval recorded per file, or per block?
- How does the record of a project survive a move or a rename of its
  folder (the project's ID)?
- Does `shared/` need a size limit, or a cleanup, now that a VM writes
  into it?
