# Talos mount namespaces, kubelet `extraMounts` and workload isolation

How the ZFS mounts created by this driver reach the NFS server pod, `csi-node`,
the toolbox and consumer pods on Talos, with and without Talos **workload
isolation** (`SecurityProfileConfig.workloadIsolation`). Also records why the
kubelet `extraMounts` entry for the pool path is **not** required for pools under
`/var/mnt`, and why datasets keep ZFS automount instead of `canmount=noauto`.

Everything here was checked against the Talos **v1.14.5** source, the Talos
v1.14 documentation, and a live single-node cluster (2026-11-02). Statements
that rest only on kernel semantics, without a live test, are marked as such.
Decision record: [design-decisions.md](design-decisions.md) ADR-0046.

---

## 1. Background: mount namespaces and propagation

- A **mount namespace** is a process's own copy of the mount table. A new one
  (`clone(CLONE_NEWNS)` / `unshare -m`) starts as a **copy** of the parent's
  table: same filesystems, same paths, same files. It is not a new root
  filesystem.
- After the copy, every mount has its own **propagation type**, set **per
  mount** (`mount --make-shared|slave|private <path>`, `r` prefix = recursive):

  | Type | Meaning | `mountinfo` tag |
  | --- | --- | --- |
  | shared | mount/unmount events below it go to and come from all peers | `shared:N` |
  | slave | receives events from its master, sends nothing back | `master:N` |
  | private | no events in or out | (none) |

- When a namespace is copied, each shared mount's copy joins the **same peer
  group** (`shared:N` with the same N). So two namespaces whose mounts are all
  shared behave like one namespace for mounts below those points.
- Kubernetes `mountPropagation` maps to this: `HostToContainer` = `rslave`,
  `Bidirectional` = `rshared`, `None` = `rprivate`.

## 2. Who lives where on Talos

```
host mount namespace (machined = PID 1)
│   zfs-service (ZFS extension) imports pool, auto-mounts datasets
│   /var/mnt/<pool>/...                                 shared:N
│
├── sandboxd (PID 172 on the test node) – CLONE_NEWNS|CLONE_NEWPID
│   └── isolation ON: CRI containerd runs here
│
└── CRI containerd (host ns when isolation is OFF)
    ├── kubelet container  (own mount ns, built-in binds, see below)
    └── pod containers     (own mount ns; hostPath sources resolved by
                            containerd/runc in containerd's namespace)
```

- **kubelet** runs as a container started through the CRI containerd socket
  (`CRIContainerdAddress`), with rootfs propagation `shared`. Talos v1.14.5
  `internal/app/machined/pkg/system/services/kubelet.go` always adds a fixed set
  of binds, among them:
  - `/var/lib/kubelet` with `rbind,rshared,rw`
  - `/var/mnt` (`constants.UserVolumeMountPoint`) with `rbind,rslave,ro`

  `machine.kubelet.extraMounts` are appended after these, unconditionally.
- **pod hostPath volumes** are bind-mounted by containerd/runc when the
  container is created, in **containerd's** mount namespace. So the source of a
  pod's hostPath is what containerd sees. The kubelet is still involved:
  before creating the container, `hostPathMounter.SetUp` → `checkType`
  (`pkg/volume/hostpath/host_path.go`) checks the path's `type` in the
  **kubelet's** mount namespace. All hostPaths in this chart are typed
  (`Directory`, `DirectoryOrCreate`), so the path must also exist **inside the
  kubelet container**. For `/var/mnt/...` the built-in bind provides that.
  `DirectoryOrCreate` could not create a missing directory through that
  read-only bind; harmless for paths that already exist, such as `/var/mnt` or
  a pool mountpoint.
- **Talos docs (v1.14, user volumes)**: volumes mounted at `/var/mnt/<name>` are
  "automatically propagated into the kubelet container". Separately, the v1.14
  upgrade guide (`upgrading-talos.mdx`, migration to the new multi-document
  machine config) says `.machine.kubelet.extraMounts` "has no equivalent in the
  new documents", i.e. the new config format cannot express `extraMounts` at
  all. The v1.12/v1.13 docs still document `extraMounts` in the legacy format.

## 3. `extraMounts` for a pool under `/var/mnt` is redundant

Live evidence (kubelet `/proc/<kubelet-pid>/mountinfo`, isolation off, with the
extraMount `/var/mnt/spinning-archive` `rbind,rshared,rw` still configured):

- Every `/var/mnt/spinning-archive/...` mount appears **twice** in the kubelet:
  once below the built-in `/var/mnt` bind (`master:N`, i.e. slave of the host
  peer group) and once below the extraMount (`shared:N`, same N as on the host).
- Datasets created after the kubelet started appear in both copies.

What each consumer actually needs:

| Consumer | Needs | Provided by |
| --- | --- | --- |
| kubelet container | see `/var/mnt/...` (read, and hostPath `type` check) | built-in `/var/mnt` `rslave,ro` |
| NFS pod / toolbox / csi-node hostPath under `/var/mnt` | source resolvable + host→pod propagation | containerd's namespace (host or sandbox, all `shared`) + `HostToContainer` |
| discovery / csi-node / toolbox host-exec | create mounts on the host | `nsenter -t 1 -m` (host namespace), no hostPath needed |
| CSI publish (bind into pod volume dir) | new mount reaches pod | `/var/lib/kubelet` built-in `rshared` + chart `Bidirectional` `pods-mount-dir` |

None of these rows uses the extraMount. Nothing in the driver creates a mount
**inside the kubelet's** `/var/mnt` that would have to propagate back to the
host, so the built-in one-way (`rslave`) bind is enough.

**When an extraMount is still needed:** a pool mounted **outside** the built-in
kubelet binds (e.g. `/var/lib/tank` or `/tank`) that a pod uses as a typed
hostPath: the kubelet's `type` check (section 2) runs in the kubelet container
and fails if the path is not visible there. Pools under `/var/mnt` do not need
one.

**Not re-tested:** removing the extraMount and rebooting. The prediction (no
change in behavior) follows from the table above and the live double-mount
evidence. After removal, verify with the commands in section 9.

## 4. Workload isolation

### 4.1 What it changes

Talos v1.14.5:

- `internal/app/machined/pkg/system/services/cri.go`: when
  `sandboxd.IsolationEnabled(r)`, the CRI containerd service is started
  `WithSandbox`, i.e. inside sandboxd. It is the only service that uses
  `WithSandbox`; the kubelet, etcd and all pods are started through CRI
  containerd and therefore end up inside the sandbox as well.
- Isolation is on only when a `SecurityProfileConfig` document sets
  `workloadIsolation: true`. Changing it needs a reboot.
- `sandboxd/runner.go`: `Cloneflags = CLONE_NEWPID | CLONE_NEWNS`. No new user,
  network, UTS or IPC namespace; no `chroot`/`pivot_root`.
- `sandboxd/init.go`: sandboxd is **PID 1 inside the new PID namespace** and
  forks the sandboxed service (CRI containerd) from there.
- sandboxd runs even with isolation **off** (PID 172 on the test node); only CRI
  is not placed in it.

**PID 1 changes with isolation.** `hostPID: true` means "do not create a new
PID namespace": the pod joins the PID namespace of containerd, which with
isolation **on** is the sandbox's. In such a pod, PID 1 is **sandboxd**, not
machined, and `nsenter -t 1` enters sandboxd's namespaces. The Talos
SecurityProfileConfig docs describe isolation as isolating the container plane
"from `machined` (PID 1)", and the v1.14 release notes say the kubelet can no
longer find `iscsid` "across the sandbox PID namespace boundary". The test node
runs with isolation **off** (containerd in the host namespaces, sandboxd = PID
172), so every live observation below of "PID 1" means machined; the isolation
case is derived from source and docs.

### 4.2 Why mounts still propagate

The sandbox namespace is a `CLONE_NEWNS` **copy** of the host's, and every mount
in it except `/proc` stays shared in the same peer groups. Live comparison
(2026-11-02):

- host: 1004 mounts, all `shared`.
- sandbox (`/proc/172/mountinfo`): 1005 mounts. 1003 `shared` with **the same
  peer group IDs** as the host, plus two private `/proc` mounts (section 4.4).
- All 128 `/var/mnt` mounts have identical `shared:N` in host and sandbox.
- The ZFS dataset mounts were created by `zfs-service` **after** sandboxd
  started, and they are present in the sandbox: host→sandbox propagation works.

Live test, under `spinning-archive/verify_zfs_functions` (destroyed afterwards):

| Step | Result |
| --- | --- |
| `zfs create` run via `nsenter -t 172 -m -p` (inside the sandbox) | auto-mounted, `mounted yes` |
| same dataset seen in host ns (PID 1), NFS pod, `csi-node`, kubelet | yes, all |
| file written through the mountpoint | stored in the **child** dataset, not the parent |
| `zfs destroy` | succeeded; 0 leftover mounts in any namespace |

So sandbox→host propagation works as well: the two namespaces are peers. This
test is also the closest live stand-in for the isolation case: with isolation
on, the driver's `nsenter -t 1` lands in exactly this namespace (section 4.1).

**Not tested:** a full PVC lifecycle with isolation actually enabled (needs a
reboot), and SELinux in `enforcing` mode (the node runs `permissive`; sandboxd
runs as `sandboxd_t`, and `nsenter` into it under enforcing was not tried).

### 4.3 Where the ZFS binaries come from

The driver images contain **no** ZFS userspace. They use the host's:

- `discovery`/`csi-node`: [internal/zpool/hostexec.go](../internal/zpool/hostexec.go)
  probes `/proc/<pid>/root` for the binary and runs
  `nsenter --target 1 --mount --uts --ipc --net -- <binary>`.
- `toolbox`: ConfigMap wrapper scripts `nsenter -t <pid> -m -u -i -n -p zfs ...`.

Which namespaces `nsenter -t 1` enters depends on isolation (section 4.1):

- **Isolation off** (observed): PID 1 is machined, so the commands run in the
  host namespaces.
- **Isolation on** (derived, not observed): PID 1 is sandboxd, so the commands
  run in the sandbox's mount namespace. This still works, for three reasons:
  1. the sandbox and host mount namespaces are peers (section 4.2), so a mount
     created there also appears on the host;
  2. sandboxd does no `chroot`/`pivot_root`, so the sandbox sees the host's
     root and the same `/usr/local/sbin/zfs`;
  3. the caller is in sandboxd's PID namespace (`hostPID`), so `/proc/self`
     resolves in the sandbox's `/proc` (section 5).

Live (isolation off): `/usr/local/sbin/zfs` has the same inode (513) and
device (35) seen from PID 1 and from PID 172, and `zfs version` reports
`zfs-2.4.4-1` / `zfs-kmod-2.4.4-1` in both.

### 4.4 `/proc` in the sandbox, and what isolation actually protects

sandboxd's init (`sandboxd/init.go`) does, in the new namespace:

```go
syscall.Mount("", "/proc", "", syscall.MS_PRIVATE|syscall.MS_REC, "")
syscall.Mount("proc", "/proc", "proc", flags, "")
```

1. The first call has no source and no filesystem type, only propagation flags.
   It **creates no mount**. It changes the propagation of the existing `/proc`
   mount — the one copied from the host, still in the host's peer group
   (`shared:8` on the test node) — to **private**, in this namespace only.
   "Detach" here means "stop propagating", not "unmount".
2. The second call mounts a **new procfs instance on top** of it. A procfs shows
   the PID namespace of the process that mounts it, so the sandbox sees its own
   PIDs. Without step 1, this new mount would propagate to the host's `/proc`
   (peer group) and cover machined's `/proc` with the sandbox's view.

Live (`/proc/172/mountinfo`):

```
68 61 0:24 / /proc rw,... - proc proc rw     # copy of host procfs (host /proc is also dev 0:24)
86 68 0:50 / /proc rw,... - proc proc rw     # new procfs, stacked on mount 68
```

Both have no `shared:`/`master:` tag, i.e. private.

The new procfs is **stacked**, not a replacement. A process in the sandbox that
unmounts mount 86 sees the host procfs again: host PIDs, `/proc/<machined>/fd`,
`/proc/1/ns/*`. This needs `CAP_SYS_ADMIN` in the initial user namespace
(sandboxd creates no user namespace, so the mount is not `MNT_LOCKED`). This was
derived from kernel semantics, not tried live.

Consequence: workload isolation separates **processes** (machined, its file
descriptors and API socket) from **unprivileged** workloads. It does not
separate filesystems, and it does not contain privileged pods: with
`CAP_SYS_ADMIN` a pod can remove the `/proc` overmount and reach host PIDs.
`hostPID: true` alone no longer reaches the host with isolation on; it only
gives the sandbox's PID namespace. That is also why the separate mount
namespace barely differs from the host's: it exists mainly so the new PID
namespace can have its own `/proc`.

## 5. Trap: entering the mount namespace without the PID namespace

Observed live: `nsenter -t 172 -m zfs ...` (sandbox **mount** namespace, but
the caller's PID namespace) made:

- `zfs get mounted` report `no` for datasets that are mounted, and
- `zfs destroy` fail with `dataset is busy`.

libzfs reads the mount table from `MNTTAB`, defined as `/proc/self/mounts`
(`lib/libspl/include/os/linux/sys/mnttab.h`). In the sandbox mount namespace
`/proc` is the sandbox's procfs (section 4.4). The kernel's
`proc_self_get_link` (`fs/proc/self.c`) returns `-ENOENT` when the caller has
no PID in that procfs's PID namespace. So a process from outside the sandbox
PID namespace cannot open `/proc/self/mounts` at all: libzfs gets **no** mount
table, not a wrong one. Adding `-p` (`nsenter -t 172 -m -p`) fixed both.

**The rule:** the caller must be in the PID namespace that the target mount
namespace's `/proc` belongs to. The driver satisfies it in both modes, because
host-exec pods run with `hostPID: true` and target PID 1:

- isolation off: the caller and PID 1 (machined) share the host PID namespace,
  and the host mount namespace's `/proc` is the host procfs;
- isolation on: the caller and PID 1 (sandboxd) share the sandbox PID
  namespace, and the sandbox mount namespace's `/proc` is the sandbox procfs.

`hostexec.go` passes no `--pid`; that is correct only because of `hostPID`.
Do not drop `hostPID` from a host-exec pod, and do not target a PID whose
mount namespace's `/proc` belongs to a PID namespace the caller is not in
(e.g. sandboxd's PID as seen from the host while isolation is off). See
[known-pitfalls.md](known-pitfalls.md) class 25.

## 6. Why not `canmount=noauto` and mount on demand

Idea: create datasets with `canmount=noauto` and mount them only when needed,
in the namespace of the kubelet/pods, so a dataset is "always" mounted where it
is used. Rejected:

- **No namespace gain.** Host and sandbox are peers (section 4.2); a mount made
  in either is visible in both. Mounting "in the sandbox" changes nothing.
- **NFS needs permanent mounts.** Exports must be mounted the whole time the
  NFS server serves them, independent of any pod on the server node. On-demand
  mounting would need its own reconciler for every boot, pool import and
  takeover.
- **Wider parent-leak window.** With `noauto`, nothing mounts the dataset after
  a reboot or pool import until the driver does. In that window the mountpoint
  is a plain directory in the parent dataset — exactly the failure from ADR-0016
  (data written to the parent).
- **Same failure mode.** An explicit `zfs mount` can fail or land in the wrong
  namespace just like automount. The fix is the same either way: **verify**.

Better: keep automount and **verify the mount in the namespace that uses it**
before use. A path is good only if that namespace's `/proc/self/mountinfo` has
an entry with fstype `zfs`, mount point = the path, and source = the expected
dataset. Check it in discovery after create, in the NFS controller before
`exportfs`, and in `csi-node` before the bind mount. Not implemented yet, see
[future-work.md](future-work.md) "Verify dataset mounts before use".

## 7. What could break this

- A future Talos release making sandbox mounts slave/private, or adding
  `chroot`/`pivot_root` to sandboxd. Re-check section 9 after Talos upgrades.
- Pools mounted outside `/var/mnt` (need an extraMount, section 3).
- SELinux `enforcing` with isolation (untested).
- Host-exec without `hostPID`, or targeting a PID whose mount namespace's
  `/proc` belongs to another PID namespace (section 5).
- Workload isolation as a whole was only derived from source and docs plus the
  sandbox-namespace test in section 4.2, not run end to end.

## 8. Relation to older docs

[known-pitfalls.md](known-pitfalls.md) class 15, ADR-0016, ADR-0033 and
[THOUGHTS.md](../THOUGHTS.md) say the Talos kubelet only sees or propagates
paths listed in `machine.kubelet.extraMounts` and that pods otherwise get an
empty directory. That is **not true for `/var/mnt`** (built-in bind, section 2)
and not how pod hostPaths are resolved (containerd, section 2). The field
observation in class 15 (chroot mode left datasets unmounted) stands; the
explanation that cites `extraMounts` does not. `nsenter` remains the default.

## 9. Re-verification commands

```sh
export TALOSCONFIG=... ; N=<node-ip>

# isolation state: look for the SecurityProfileConfig document
# (workloadIsolation: true) in the node's machine config
talosctl -n $N get machineconfig -o yaml | grep -i workloadIsolation

# PIDs: sandboxd, kubelet (host PID namespace)
talosctl -n $N processes | grep -E 'sandboxd|kubelet'

# host mount table, always the host view (read by machined)
talosctl -n $N read /proc/1/mountinfo | grep ' /var/mnt' | awk '{print $5, $7}' | sort > /tmp/h

# sandbox mount table, from the toolbox (hostPID, privileged):
#   isolation off: /proc/<sandboxd-host-pid>/mountinfo
#   isolation on:  /proc/1/mountinfo  (PID 1 is sandboxd there)
grep ' /var/mnt' /proc/<pid>/mountinfo | awk '{print $5, $7}' | sort > /tmp/s
diff /tmp/h /tmp/s && echo identical

# kubelet sees /var/mnt via the built-in bind (look for master:N)
grep ' /var/mnt' /proc/<kubelet>/mountinfo | head

# a dataset is really mounted (fstype zfs, source = dataset)
talosctl -n $N read /proc/1/mountinfo | awk '$5 == "/var/mnt/<pool>/<ds>"'
```

When entering the sandbox by hand from the host PID namespace, always use both
`-m` and `-p` (`nsenter -t <sandboxd> -m -p`), see section 5.
