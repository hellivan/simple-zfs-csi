# Design Decisions

An append-only log of architectural decisions (ADR-lite). Each entry records the
decision, the context, the options weighed, and the consequences. Newest first.

The complementary conventions doc is [api-conventions.md](api-conventions.md);
the build plan is [implementation-strategy.md](implementation-strategy.md);
recurring bug classes and their guards are catalogued in
[known-pitfalls.md](known-pitfalls.md); step-by-step operational procedures are
in [runbooks.md](runbooks.md).

---

## ADR-0045 — Remove the `chroot` host-exec mode; keep `nsenter` (and the mode switch)

**Status:** Accepted (2026-12) · **Scope:** `internal/zpool/hostexec.go` (`HostExecChroot`, `HostExec.HostRoot` removed; `HostExec.Validate` added), the `--host-root` flag of `zpool-discovery`/`csi-node`/`zpool-scrub`, Helm `hostExec.hostRootPath` and the `host-root` volumes/mounts of the discovery, csi-node, toolbox and scrub templates, docs · **Supersedes** the "`chroot` stays available" consequence of ADR-0016 · **Builds on** ADR-0016, [known-pitfalls.md](known-pitfalls.md) class 15.

### Context

Host-exec had three modes: none (in-image tools), `chroot` and `nsenter`. ADR-0016 made `nsenter` the default because `chroot` cannot create host mounts on Talos, but kept `chroot` selectable for "non-Talos hosts / read-only use". In practice nothing used it: the only deployment is Talos on `nsenter`, and the chroot paths were untested beyond command-line construction.

`chroot` was also a footgun: used with a mount-creating command (`zfs create`, `mount`, `mkfs`) on a host whose `/` is not a shared mount, it silently left datasets unmounted on the host and wrote data into the parent dataset (class 15). It cost code in three binaries, four chart templates (a `host-root` volume, a `Bidirectional` mount with a long justification, a `--host-root` arg and a toolbox wrapper branch) and a `hostRootPath` value in three components.

The one realistic reason to keep it is an environment where `nsenter` is unavailable but a `/host` mount is allowed (for example a policy that forbids `hostPID` while still allowing a privileged hostPath mount). We know of no such environment; both modes need a privileged pod.

### Decision

1. **Remove the `chroot` mode and everything that exists only for it** (see Scope). On a mount-creating path it is unsafe on the only supported platform, and nothing uses it.
2. **Keep the mode concept.** `HostExec.Mode` stays a switch (`""`/`none` and `nsenter` today) with a single place (`BuildRunner`) where a mechanism is added, so a future mode (including `chroot`, if a real environment needs it) is a local change rather than a redesign.
3. **Fail fast on unsupported values.** `HostExec.Validate` is called at startup by every binary, and the chart rejects any `hostExec.mode` other than `nsenter` at render time (`simple-zfs-csi.hostExecMode`), with a message that names this ADR. Previously an unknown mode only failed on the first host command.

### Alternatives considered

- **Keep `chroot` as an unsupported escape hatch.** Rejected: it is untested, unsafe for mount-creating commands, and carries the largest share of the chart complexity.
- **Remove the mode switch entirely and hard-code `nsenter`.** Rejected: the in-image (`none`) mode is a real, cheap option for custom images, and a switch is what makes re-adding a mode a small change.

### Consequences

- Rendered manifests are unchanged for default values; only unsupported `chroot` configurations now fail (at `helm template`/install time, or at startup for the binaries).
- If `chroot` is ever needed again, recover it from git history together with the Bidirectional/rshared requirements in class 15; do not re-add it as a default.
- ADR-0016 and class 15 remain as the rationale; their statements about `chroot` being selectable are superseded by this ADR.

---

## ADR-0046 — No kubelet `extraMounts` for pools under `/var/mnt`; keep ZFS automount; Talos workload isolation is compatible

**Status:** Accepted (2026-11-04), documentation only, no code change yet · **Scope:** operator guidance for Talos nodes, chart comments, [known-pitfalls.md](known-pitfalls.md) classes 15 and 25 · **Corrects:** the `extraMounts` reasoning in ADR-0016 and ADR-0033 · **Details and evidence:** [talos-mount-namespaces.md](talos-mount-namespaces.md)

### Context

The storage node's MachineConfig carried a kubelet `extraMounts` entry for the
pool path (`/var/mnt/spinning-archive`, `rbind,rshared,rw`), justified in
ADR-0016, ADR-0033, class 15 and the chart comments by "the Talos kubelet only
sees paths listed in `extraMounts`". Workload isolation
(`SecurityProfileConfig.workloadIsolation: true`, default for new Talos
clusters) is planned, and earlier the chroot mode left datasets unmounted with
data written into the parent dataset. The question was whether the
extraMount is needed, whether isolation breaks mount propagation or binary
access, and whether datasets should use `canmount=noauto`.

Facts (Talos v1.14.5 source, Talos v1.14 docs, live node on 2026-11-02):

- Talos always binds `/var/mnt` into the kubelet (`rbind,rslave,ro`). The live
  kubelet had every pool mount twice (built-in `master:N` and extraMount
  `shared:N`).
- Pod hostPath sources are bind-mounted by containerd/runc in containerd's
  mount namespace. The kubelet only checks a typed hostPath's `type` in its own
  namespace (`hostPathMounter.SetUp` → `checkType`); for `/var/mnt` that check
  passes through the built-in bind.
- Isolation runs CRI containerd (and through it the kubelet and all pods) in
  sandboxd's `CLONE_NEWNS|CLONE_NEWPID` namespace. That namespace is a copy of
  the host's with the same shared peer groups for all mounts except `/proc`.
  A `zfs create` inside the sandbox auto-mounted, was visible on the host, in
  the NFS pod, csi-node and kubelet, stored data in the child dataset, and was
  destroyed without leftovers.
- sandboxd is PID 1 of the sandbox PID namespace. With isolation on, a
  `hostPID: true` pod joins that namespace, so its PID 1 is **sandboxd**, not
  machined, and `nsenter -t 1` enters the sandbox namespaces. The live node
  runs with isolation off, so this case was derived from source and docs, not
  observed.
- ZFS binaries come from the host root (sandboxd does no `chroot`/`pivot_root`);
  same binary inode and `zfs version` from host and sandbox.

### Decisions

1. **No `extraMounts` for pools mounted under `/var/mnt`.** It is redundant with
   the built-in bind. An extraMount is only needed for a pool outside the
   built-in kubelet binds that is used as a typed hostPath (the kubelet's type
   check runs inside the kubelet container).
2. **Workload isolation is expected to work** without driver changes, as long as
   host-exec targets PID 1 with `hostPID: true`: PID 1 is then sandboxd, whose
   mount namespace is a peer of the host's, and the caller shares its PID
   namespace. Not tested end to end.
3. **`hostPID: true` is a hard requirement for host-exec.** The caller must be
   in the PID namespace that the target mount namespace's `/proc` belongs to,
   or libzfs cannot open `/proc/self/mounts` (class 25).
4. **Keep ZFS automount; reject `canmount=noauto` + on-demand mounting.** Host
   and sandbox are mount peers, so mounting "in the sandbox" gains nothing;
   NFS exports need permanent mounts; `noauto` widens the window in which the
   mountpoint is a plain directory of the parent dataset after boot or import.
5. **Verify mounts before use** (planned, [future-work.md](future-work.md)):
   check the consuming namespace's mountinfo for an fstype `zfs` mount of the
   expected dataset at the path, in discovery after create, before `exportfs`,
   and before the csi-node bind mount.
6. `nsenter` stays the default host-exec mode (ADR-0016 decision unchanged).

### Consequences

- The extraMount can be removed from MachineConfig for `/var/mnt` pools.
  Removal itself was not tested live; verify with the commands in
  talos-mount-namespaces.md section 9 afterwards.
- Not tested: a full PVC lifecycle with isolation enabled, SELinux `enforcing`.
- A future Talos release that changes sandbox propagation would break decision 2;
  re-check after Talos upgrades.

---

## ADR-0044 — Scrubs as CRDs: `ZfsPoolScrubJob` and `ZfsPoolScrubCronJob`

**Status:** Accepted and implemented (2026-10) · **Scope:** two new CRDs, operator reconcilers (replace `ScrubReconciler`'s ConfigMap pool list), Helm `maintenance.scrub` rendering, RBAC · **Supersedes:** decisions 1 and 2 of ADR-0012 (the config-file pool list and the ConfigMap-driven CronJob reconciliation). Decisions 3 to 5 of ADR-0012 stand.

### Context

ADR-0012 configures scrubs only through `values.yaml`, rendered into an operator ConfigMap. There is no way to start a scrub on demand except `kubectl create job --from=cronjob/scrub-<guid>`, and there is no persistent per-run status. The Job/CronJob split of Kubernetes itself is a good model for both needs.

### Decisions

1. **Two namespaced CRDs, both keyed by pool GUID.**
   - `ZfsPoolScrubJob` (`spec.poolGUID`, optional `timeout`, `activeDeadlineSeconds`, `ttlSecondsAfterFinished`): one scrub run. The operator creates a native `Job` from it, owned by the CR, and mirrors the outcome into `status` (`phase` Pending/Running/Succeeded/Failed, `jobName`, `startTime`, `completionTime`, `message`).
   - `ZfsPoolScrubCronJob` (`spec.poolGUID`, `schedule`, optional `suspend`, `startingDeadlineSeconds`, `timeout`, `activeDeadlineSeconds`, history limits): the operator reconciles one native `CronJob` from it, owned by the CR. It keeps the ADR-0012 behavior: node affinity on `ZfsPool.status.currentNode`, re-pinned on takeover, and suspended while the pool is offline.

2. **Opt-in is "a CR exists".** A pool is scrubbed only if someone created a CR for it. There is no allow-list and no auto-all-pools. The Helm chart renders one `ZfsPoolScrubCronJob` per entry of `maintenance.scrub.pools`, each with a required `guid` and `schedule`. There is no enable flag (the reconcilers run whenever the operator does) and no chart-wide default schedule. The remaining defaults (`startingDeadlineSeconds`, `activeDeadlineSeconds`, `timeout`, history limits, `resources`) live under `maintenance.scrub.defaults` and apply to every CR, including hand-written ones; a CR's own field overrides them.

3. **Pod template stays in a ConfigMap, without the pool list.** Image, host-exec mode, volumes and service account still come from the chart. The ConfigMap carries only this base pod/Job template, which both reconcilers clone. The CRs carry only per-pool settings. The pool list and `defaultSchedule` move to the rendered CRs. Both reconcilers **watch the ConfigMap** and re-reconcile all their CRs when the template changes, so a chart upgrade rolls out to existing CronJobs without an operator restart.

4. **Native CronJob stays underneath.** Scheduling, `concurrencyPolicy: Forbid`, and history limits come from Kubernetes. Scheduled runs are visible as Jobs and logs, as before. Only manual runs get a CR status object. Writing scheduled-run results to `ZfsPool.status` remains deferred (ADR-0012 decision 4).

5. **No operator-side coordination of overlapping scrubs.** ZFS allows one scrub or resilver per pool at a time. Per the OpenZFS docs (zpool-scrub(8): "ZFS only allows one at a time") and `libzfs_pool.c` (`zpool_scan`), `zpool scrub` on a pool that is already scrubbing returns `EBUSY` (`cannot scrub <pool>: currently scrubbing`), and during a resilver it is also refused. `zpool scrub -w` therefore exits non-zero and `zpool-scrub` fails the Job. This covers manual vs scheduled runs, two manual Jobs and multiple CronJobs for one pool. A paused scrub is resumed by `zpool scrub` (documented behavior), and that Job then waits for it. The operator adds no "one active scrub per pool" rule. The Job's failure message is copied into `ZfsPoolScrubJob.status.message`.

6. **No retries.** Jobs use `backoffLimit: 0` and `restartPolicy: Never`: a failed scrub is a signal, not a transient error. Timeouts: the binary's `--timeout` stays below the Job's `activeDeadlineSeconds`. CronJobs additionally set `startingDeadlineSeconds` (a default of a few hours, overridable per CR) so a missed schedule after downtime is neither skipped silently nor fired arbitrarily late. A Job's timeout does not cancel the ZFS scrub itself, which keeps running in the kernel.

7. **No migration.** Existing `scrub-<guid>` CronJobs from ADR-0012 are not adopted. The feature has no users yet, and the assumption is a clean install. Anyone with old CronJobs deletes them by hand.

### Consequences

- Manual scrub: `kubectl apply` a `ZfsPoolScrubJob`. Scheduled scrub: Helm values or a `ZfsPoolScrubCronJob`.
- The ConfigMap loading and `--scrub-config-file` pool-list parsing are reduced to the template only.
- The operator needs RBAC for the two CRDs and their status.
- A manual `ZfsPoolScrubJob` for a pool with no CronJob is allowed.
- Not verified against the installed ZFS version: the `EBUSY` behavior is taken from OpenZFS master docs and source.

### Plan

1. API types, CRD generation, deepcopy.
2. `ZfsPoolScrubJob` reconciler (Job creation, node pinning, status mirroring, TTL).
3. `ZfsPoolScrubCronJob` reconciler (CronJob ownership, re-pin on takeover, suspend when offline); drop the pool list from `ScrubReconciler`.
4. Chart: CRDs, RBAC, template ConfigMap, render `ZfsPoolScrubCronJob`s from `maintenance.scrub.pools`.
5. Tests: reconciler unit tests and `helm template`; a live scrub is the manual e2e.

---

## ADR-0043 — Cross-`datasetPrefix` clones and restores are allowed by default; `rejectCrossPrefixClones` opts in to the D6 rejection, checked on the destination only

**Status:** Accepted and implemented (2026-10) · **Scope:** `internal/csi/{params,clone}.go` · **Amends:** D6 in [snapshot-lifecycle-redesign.md](snapshot-lifecycle-redesign.md) and the cross-prefix sentence in ADR-0019

### Context

D6 rejected every clone or restore whose source lived under a different `datasetPrefix` than the new volume. Its only reason was `zfs send -R <prefix>` replication: the new volume's clone origin lives under the source's prefix, so replicating the destination prefix alone is incomplete.

In practice `zfs send` does not work as a backup strategy for the dataset structure this driver builds. Clones, promotes and relocated origin snapshots make a replicated stream unreliable to keep in sync. The backup path that works is Velero with Kopia, which copies file data and does not care where a clone's origin lives. Meanwhile the rejection blocks legitimate workflows: temporary restores, Velero restores and data-moving backups that use a scratch StorageClass with a different prefix.

### Decision

- Cross-prefix clones and restores are **allowed by default**.
- A new parameter `rejectCrossPrefixClones` (boolean, default `false`) restores the D6 rejection (`InvalidArgument`). It is a normal parameter that inherits through all three layers (provisioner defaults < StorageClass < PVC annotation). It is deliberately not StorageClass-only (unlike ADR-0002's `poolGUID`/`datasetPrefix`): it only makes the driver stricter and moves no data, so a tenant cannot use it to escape any placement rule.
- The flag is read from the **destination** volume's resolved parameters only. It is applied to all three paths (standalone restore, integrated restore, direct volume clone) through `checkSamePrefix`.
- Pool, dataset type, volblocksize, fsType and property checks (D10) are unchanged and still apply to cross-prefix requests.

### Options weighed

- **Keep D6 always on.** Rejected: blocks the scratch-class workflows above and protects a replication scheme that does not work here.
- **Remove the check entirely.** Rejected: someone who does replicate per prefix still gets a safety net by setting the flag.
- **Opt-out flag (`allowCrossPrefixClone`, default off).** Rejected: the default should match how the driver is actually used, so the guard is the opt-in.
- **Require both source and destination to allow it.** Rejected. The harm D6 guards against falls on the destination's replication, so the destination's policy owner is the right decision maker. A source veto adds little, because replicating the source prefix still works with a dependent clone elsewhere, and deleting the source is already covered by dependent tracking (D12). It would also need the source's resolved flag recorded on `ZfsDataset`, `ZfsSnapshot` and group snapshot members, with defaults for old objects, and it would make a restore fail because of a setting the person restoring may not control. If protecting a source prefix from outside clones is ever needed, it should be a separate source-side flag.

### Consequences

- A volume restored across prefixes is not self-contained under its own prefix. Replicating only the destination prefix with `zfs send -R` is incomplete. This is accepted.
- The backing-clone and raw-snapshot path logic needed no change: it derives paths from the source dataset's own parent, so cross-prefix restores work in the controller already.
- Existing StorageClasses that relied on the rejection must set `rejectCrossPrefixClones: "true"` (or set it in the provisioner defaults to restore it cluster-wide).

---

## ADR-0042 — Snapshot delete strategy D: mark with `destroy -d`, promote clones off, destroy the empty backing clone

**Status:** Accepted and implemented (2026-10) · **Scope:** `internal/controller/{promote,rawlocate,zfssnapshot_controller,zfsdataset_controller}.go` · **Amends:** ADR-0020, ADR-0028, ADR-0030, ADR-0041 (everything about `@restore-source`) · **Plan:** [snapshot-delete-redesign-plan.md](snapshot-delete-redesign-plan.md)

### Context

A live `VolumeGroupSnapshot` test showed that deleting a snapshot whose restore had been promoted left `@csi-snap-*` snapshots on the
source volumes. The old design kept a second `@restore-source` self-snapshot on the backing clone and restores cloned that. Promotes
moved snapshots between datasets, and name or position based cleanup could miss them.

### Decision

- A snapshot is one raw snapshot (`<source>@csi-snap-*`) plus a backing clone. There is no `@restore-source`. Restores clone the raw snapshot.
- Every driver snapshot destroy is `zfs destroy -d`. ZFS keeps a marked snapshot while clones exist and removes it with the last clone, and the mark survives promotes (verified on OpenZFS 2.4.3).
- Snapshot delete: mark the raw snapshot, promote the clones of pinned snapshots off the backing clone (oldest first, preferring the `backing`-labelled one), destroy the backing clone, release the finalizer.
- Volume delete: first mark the clone-origin snapshot (`@clone-<name>`), then the same promote loop, then destroy.
- Nothing scans the pool. The raw snapshot is found from the backing clone's origin, a snapshot of the backing clone (if promoted), or the source. The rule is valid only before any promote of the same operation, hence mark first.
- Deletes are resumable: not finding a snapshot means it was already handled. The loud failure is the final dataset destroy, which ZFS refuses while snapshots or clones remain. `dataset is busy` is retried by the reconcile.
- No legacy handling in the driver: the cluster is migrated (S6) before the new driver runs. The allow-list is `clone-*|csi-snap-*`.
- Selecting delete targets by label is a possible future improvement (see the plan), not done.

### Consequences

Fewer ZFS objects per snapshot, no unreachable snapshots in the verified scenarios, and the behaviour is covered by exhaustive and random sequence tests on the in-memory ZFS (`lifecycle_test.go`) and by the conformance suite. Unverified: deep chains, processes holding mountpoints, other ZFS versions. Residual risk: an outside change to the clone graph before the first delete attempt can leave a snapshot unmarked.

---

## ADR-0041 — Volume deletion looks only at ZFS: drop D3 (wait for in-flight snapshots) and the CR-claim check; destroy clone-free driver snapshots before promoting

**Superseded in part by [ADR-0042](#adr-0042--snapshot-delete-strategy-d-mark-with-destroy--d-promote-clones-off-destroy-the-empty-backing-clone):** `@restore-source` and its handling no longer exist.

**Status:** Accepted (decided 2026-10-08; code to follow, see TODO.md) · **Scope:** `internal/controller/promote.go` (`checkSnapshotDependents`, `checkPendingCloneDependents`, `detachAndCleanSnapshots`, `assertDriverSnapshot`), `ZfsDatasetReconciler` delete path · **Amends:** D3 and D21 in `snapshot-lifecycle-redesign.md` · **Related:** ADR-0038, ADR-0039, ADR-0040.

### Context

D3 makes a volume delete wait while any dependent `ZfsSnapshot` is not `Ready`, to avoid
destroying the source before the snapshot's backing clone exists. It blocks on `Error` too,
so a failed snapshot (or failed group member) blocks the source delete until someone removes
the snapshot CR by hand. `assertDriverSnapshot` additionally refuses to destroy a raw
`csi-snap-*` snapshot that a live `ZfsSnapshot` claims; its own comment says it cannot fail in
any driver-driven sequence. Both read CR state inside the ZFS delete path. Meanwhile a promote
can relocate an unclaimed raw snapshot (for example a group snapshot between the atomic exec
and the child CRs) onto another snapshot's backing clone, where nothing finds it.

### What Kubernetes already protects (verified)

- Standalone `VolumeSnapshot`: external-snapshotter puts `pvc-as-source-protection` on the
  source PVC until the snapshot is Ready (`createSnapshotContent` -> `ensurePVCFinalizer`;
  `lifecycle-protection-matrix.md` §5.2). D3 was redundant for CO-driven flows.
- PVC clone: external-provisioner puts `cloning-protection` on the source PVC
  (matrix §5.1). D21 only added direct-CR-deletion and crash-window protection (matrix §6.3).
- **Group snapshots: nothing.** In kubernetes-csi/external-snapshotter at `7c90fdd`
  (2026-10-08) `ensurePVCFinalizer` is called only from the standalone `createSnapshotContent`;
  `groupsnapshot_controller_helper.go` never adds `pvc-as-source-protection`. A source PVC can
  be deleted while a group snapshot is in flight. Accepted under the principle below.

### Principle

A snapshot, a restore (clone PVC) or a group snapshot is complete only when it is Ready.
Until then nobody can rely on it, so deleting its source before that is the user's choice
and risk (ADR-0040). The volume delete does not wait for work that is not finished.

### Decision

1. **Drop D3.** A volume delete never waits for snapshot CRs. ZFS is the failsafe: a snapshot
   with a clone cannot be destroyed (the clone is promoted away), and a snapshot without one has
   nothing to preserve.
2. **Drop the CR-claim clause of `assertDriverSnapshot`.** The name allow-list (D18) stays.
3. **Order:** in each round, first check every snapshot of the dataset against the name
   allow-list (D18; a foreign snapshot refuses the delete, exactly as today), then destroy every
   driver-named snapshot that has no clones, then promote the clones of what remains. No phantom snapshot is promoted onto a
   clone that does not own it.
4. A `ZfsSnapshot` or `ZfsGroupSnapshot` whose raw snapshot or source dataset vanished mid-way
   fails loudly (`phase=Error`, clear message) and is never re-taken (ADR-0038, ADR-0039).
5. **Drop D21 too** (`checkPendingCloneDependents`: block while a `ZfsDataset` declares this
   volume as its source but its own dataset does not exist yet). It is the same situation as
   D3 for a restore or direct clone and follows from the same principle. A pending restore
   whose source is destroyed fails loudly ("source not found"). A pending restore of a snapshot
   can be retried; a pending direct PVC clone cannot, because its source data is gone. Accepted.

### Consequences

- Deleting a PVC while its snapshot is still being taken loses that snapshot; the user sees a
  loud `Error` and retries. Accepted: the user owns it (ADR-0040).
- No stuck source deletes caused by `Error` snapshots.
- The volume delete reads ZFS state only, apart from `assertKnownDatasets` (which lists CRs
  only to recognise datasets the driver owns, not to block).
- The "known limitation" in ADR-0039 gets a simpler outcome: the raw group snapshot is destroyed
  on the source in both orderings of standalone snapshots.

---

## ADR-0040 — Two layers: the CRs are an operator system with their own rules; the CSI driver is a client of them

**Status:** Accepted · **Scope:** project-wide principle · **Related:** ADR-0035, ADR-0038, ADR-0039.

**Principle.** The project has two separate layers with separate responsibilities:

1. **The CR layer (operator pattern).** `ZfsDataset`, `ZfsSnapshot`, `ZfsGroupSnapshot` and
   the rest are declarative resources. Someone declares one and the controllers try to
   fulfil it, with eventual consistency. The CRs have their own lifecycle rules
   (ADR-0038: `provisionedAt` freezes provisioning; Ready/Lost is only observed; a missing
   source leaves a resource unfulfilled until it returns). The CR layer knows nothing
   about CSI.
2. **The CSI layer.** The driver translates CSI RPCs into CR operations (create a CR, wait,
   delete a CR). It uses the CRs but is not the CRs. It must follow the CSI spec and
   Kubernetes' rules for the RPCs it serves.

**Consequences.**
- A rule from the CSI spec is enforced in the CSI layer, not pushed down into the CRs.
  Example (ADR-0035/0039): the spec's "a group member can't be deleted stand-alone" binds
  the `DeleteSnapshot` RPC, so the RPC refuses (`INVALID_ARGUMENT`) when
  `Spec.GroupSnapshotID` is set. Deleting the `ZfsSnapshot` CR directly is a CR-layer
  action and stays allowed; the normal delete path runs and the group's status reflects it.
- Conversely, CR-layer behaviour does not bend to CSI convenience. The CRs stay valid
  without the driver, and the CR layer carries no RPC-specific guards.
- When a design question arises, first decide which layer it belongs to. Spec conformance
  and error codes go in the CSI layer. Provisioning, freezing, observation and cleanup go
  in the controllers.
- Manual edits to the underlying primitives or to CRs outside the CSI path are the
  user's responsibility (ADR-0038); the CR layer does not defend against them.

---

## ADR-0039 — `ZfsGroupSnapshot`: a plain resource that takes one atomic snapshot, creates the child `ZfsSnapshot`s, and cascades deletion through a finalizer

**Status:** Accepted (design; not yet implemented) · **Scope:** future `ZfsGroupSnapshot` CRD and reconciler, `ZfsSnapshot.Spec.GroupSnapshotID`, CSI `GroupController` · **Related:** ADR-0038 (the freeze rule this builds on), ADR-0035 (partly superseded, see below), [volumegroupsnapshot-design.md](volumegroupsnapshot-design.md).

### Context

The design for Kubernetes `VolumeGroupSnapshot` support went through several rounds
(ownerReference cascade with no parent finalizer; a Job-style resource that stops
mattering once complete; a guard on child deletion). The CSI spec does not know our
CRs, so every one of those was our own choice. This ADR records the final one.

### Decision

1. **Name and kind.** `ZfsGroupSnapshot` (cluster-scoped). Not `...Job`: it is an
   ordinary resource that happens to do its work once.
2. **Members are recorded first.** `Spec.Members` (source volume, dataset, raw
   snapshot name, child CR name, ...) is fixed at creation, before anything is
   touched. It is the group's authoritative member list.
3. **Provisioning order.** On the node hosting the pool the group reconciler
   (a) runs one atomic multi-name `zfs snapshot` for all members, (b) reads
   `status.creationTime` once from a raw snapshot, (c) creates the child
   `ZfsSnapshot`s with `Spec.GroupSnapshotID` set. A child never runs
   `zfs snapshot` itself; it adopts the raw snapshot and builds the backing clone and
   `@restore-source` like any standalone snapshot.
4. **`provisionedAt`** is stamped when all children have been Ready for the first
   time (the same meaning as on every other kind, ADR-0038). From then on the group
   creates nothing again.
5. **Before `provisionedAt`** the group may recreate a missing child and may retry.
   The exec is guarded by the three-way check already in the design (all raw
   snapshots exist: adopt; none exist: exec; some exist: `Error`, never fill the
   gap). A raw snapshot destroyed by hand between the exec and `provisionedAt`
   leaves that child unfulfilled; nothing outside has seen the instant, and that is
   the same outcome as any source going missing during provisioning (eventual
   consistency). No separate "exec happened" marker is kept (`snapshotTakenAt` is a
   possible later addition that would hold the real on-disk timestamp).
6. **Status is derived.** The group's Ready/Lost is computed from the child objects
   named in `Spec.Members` (do they exist, what is their phase). It is read from the
   API cache with no ZFS call, is informational, and never creates anything.
7. **Deletion.** The group has a finalizer. On deletion it deletes each child named
   in `Spec.Members` directly (NotFound means already gone), waits until all of them
   are gone, then releases the finalizer. There is **no `ownerReference`**: one
   mechanism, explicit and easy to reason about, instead of two.
   If the group is deleted before `provisionedAt`, a member whose child CR does not
   exist (never created, or not yet) may still have its raw `csi-snap-*` snapshot from
   the atomic exec. For such members the finalizer destroys that raw snapshot if it
   exists (it has no clone yet, so this is safe); after `provisionedAt` a missing child
   means the child already cleaned up and the group touches no ZFS object. A group in
   `Terminating` never creates or recreates a child.
8. **Children are never blocked from deleting.** `GroupSnapshotID` is a loose
   reference. Deleting one child is allowed at the CR level; it can show up in the
   group's derived status and does nothing else. The CRD-layer group-liveness guard
   that ADR-0035 deferred is dropped for good.
9. **A retried create while the group is `Terminating`.** Kubernetes already refuses
   a second object with the same name, but our `CreateVolumeGroupSnapshot` handler
   must turn "found it, and it is being deleted" into `Aborted` so the sidecar
   retries, and must not treat it as an existing healthy group.

### CSI contract (read from the vendored spec v1.11.0)

- `GetVolumeGroupSnapshot` is mandatory when we advertise
  `CREATE_DELETE_GET_VOLUME_GROUP_SNAPSHOT` (`spec.md:3091`). It returns the group
  with `group_snapshot_id`, `snapshots`, `creation_time` and `ready_to_use` (all
  REQUIRED), or `NOT_FOUND` if the group "does not exist any more".
- `snapshot_ids` on Get and Delete is REQUIRED; an SP that can detect a mismatch
  SHOULD report it as `INVALID_ARGUMENT`. We compare it with **`Spec.Members`, not
  with the live children**: the list the CO sends is the one we returned at create
  time and never changes, while a child may have been deleted since. Comparing
  against live children would make a group with one deleted member undeletable.
- `creation_time` is REQUIRED on every Get. It is `status.creationTime`, recorded
  once (it is not `provisionedAt`, which is the first-Ready time), so Get keeps
  working after a child is deleted.
- `ready_to_use` MUST be false if any listed snapshot is not ready and SHOULD be
  true if all are. The contract does not define a group that has lost a member while
  the group object still exists. We fail the call, as the reference
  drivers do (Ceph-CSI `group/group_snapshot.go:52-116` fails the whole Get if a member
  can't be resolved, with `Internal`/`Aborted`; csi-driver-host-path
  `groupcontrollerserver.go:224-276` does the same): `FAILED_PRECONDITION` naming the
  lost member (the spec lists no code for this case, so this is our choice). No partial
  list and no placeholder. `NOT_FOUND` only once the group object is gone. The
  `ZfsGroupSnapshot` CR still shows the true state.

  **Group provisioning flow and what Get answers at each step** (agent, `provision` in
  `zfsgroupsnapshot_controller.go`; Get in `groupcontroller.go`):

  1. `Create` RPC makes the `ZfsGroupSnapshot` (members fixed, `status` empty). Get: `ABORTED`
     (`creationTime` is unset: "has not been taken yet").
  2. The agent runs ONE atomic `zfs snapshot` for all members' raw snapshots (same txg).
     Nothing is visible in Kubernetes yet. Get: `ABORTED`.
  3. The agent writes `status.creationTime` (read once from the first raw snapshot). Get:
     passes the `creationTime` check but the member `ZfsSnapshot`s do not exist yet, and
     `provisionedAt` is unset: `ABORTED` ("still being provisioned"). This is the short window
     in which an earlier version wrongly answered `FAILED_PRECONDITION` "member no longer
     exists".
  4. The agent creates the member `ZfsSnapshot`s (`ensureChildren`; each adopts its raw
     snapshot and builds its backing clone). Get: members that exist are listed; a member not
     created yet still gives `ABORTED`; `ready_to_use` is false until all members are ready.
  5. All members Ready: the group becomes Ready and `provisionedAt` is stamped once. Get: full
     group, `ready_to_use` true.
  6. From `provisionedAt` on the group is frozen: nothing is created again. A member that
     vanishes now is really lost: Get returns `FAILED_PRECONDITION` naming it (the group goes
     `Lost`).

  The only discriminator between "not created yet" (`ABORTED`, retry) and "lost"
  (`FAILED_PRECONDITION`) is `status.provisionedAt`. `Create` is unaffected: it waits for Ready.

  **Get decision table** (request `snapshot_ids` vs `Spec.Members`, then members vs live
  children; compared as sets, order ignored):

  | Situation | Ceph-CSI | csi-driver-host-path | Ours |
  |---|---|---|---|
  | `snapshot_ids` equals `Spec.Members`, all children exist | full group | full group | full group; `ready_to_use` false while any child is not ready |
  | `snapshot_ids` shorter than members | request ignored | `INVALID_ARGUMENT` | `INVALID_ARGUMENT` |
  | `snapshot_ids` longer than members | request ignored | `INVALID_ARGUMENT` | `INVALID_ARGUMENT` |
  | same length, different IDs | request ignored | `INVALID_ARGUMENT` | `INVALID_ARGUMENT` |
  | IDs match but a member's CR is gone, group not yet `provisionedAt` | whole call fails (`Internal`/`Aborted`) | lookup error returned | `ABORTED` ("still being provisioned"; retry) |
  | IDs match but a member's CR is gone, group has `provisionedAt` | whole call fails (`Internal`/`Aborted`) | lookup error returned | `FAILED_PRECONDITION` naming the member |
  | group object gone | `NOT_FOUND` | `NOT_FOUND` | `NOT_FOUND` |

  Sources (read from clones, 2026-10-07): Ceph-CSI `internal/rbd/group_controllerserver.go:322-366`
  (never reads the request's `snapshot_ids`) and `internal/rbd/group/group_snapshot.go:52-116`
  (resolves every journal member, any failure fails the call); csi-driver-host-path
  `pkg/hostpath/groupcontrollerserver.go:224-276` and `pkg/state/state.go:347-367`
  (`MatchesSnapshotIDs`: sorted set comparison, any difference is `INVALID_ARGUMENT`). The
  spec says an SP that can detect a mismatch SHOULD return `INVALID_ARGUMENT`
  (`spec.md:3096-3101`, error table `:3115`). We follow host-path's strict check; Ceph skips it.
  Normal operation never mismatches (both lists come from our own create response); the
  realistic cause is a hand-written pre-provisioned `VolumeGroupSnapshotContent`.
- `DeleteVolumeGroupSnapshot` must be idempotent and delete the group and all member
  snapshots (`spec.md:3036-3043`).
- `DeleteSnapshot` for a group member: the spec says the CO SHALL NOT call it and
  that the SP MAY refuse (`spec.md:2045-2048`). We refuse it at the RPC layer:
  the controller looks up the `ZfsSnapshot` CR and, if `Spec.GroupSnapshotID` is set,
  returns `INVALID_ARGUMENT` (the spec's error table row "Snapshot is part of a group",
  `spec.md:2073`); a missing CR still returns OK. Deleting the CR directly (kubectl or
  the group finalizer) is not blocked. The upstream external-snapshotter never issues
  the RPC for members, so this only catches a non-conforming caller.

### Create and Delete RPC contract (CSI layer, ADR-0040)

`CreateVolumeGroupSnapshot` (error table `spec.md:3030-3034`; polling pattern of the
standalone `CreateSnapshot`/`waitSnapshotReady`, `internal/csi/snapshot.go`):

| Situation | Code |
|---|---|
| empty `name`, empty or duplicated `source_volume_ids` | `INVALID_ARGUMENT` |
| a source volume has no `ZfsDataset` | `NOT_FOUND` (as standalone) |
| source volumes span more than one pool | `FAILED_PRECONDITION`, nothing created (spec row "Cannot snapshot multiple volumes together") |
| group exists, different pool or different set of source volumes | `ALREADY_EXISTS` (set comparison, order ignored) |
| group exists and is `Terminating` | `ABORTED` |
| group exists in `Error` or `Lost` | `INTERNAL` with the group's message (as standalone) |
| not Ready before `CreateTimeout` | `DEADLINE_EXCEEDED` (sidecar retries) |
| success | members in `Spec.Members` order via `snapshotMessage` with `group_snapshot_id` set; `creation_time` = `status.creationTime`; `ready_to_use` true |

`DeleteVolumeGroupSnapshot`: `snapshot_ids` compared with `Spec.Members` as sets
(`INVALID_ARGUMENT` on a mismatch), then delete the `ZfsGroupSnapshot` object; `NotFound` is
OK; fire-and-forget like the standalone `DeleteSnapshot` (`snapshot.go:87`), the finalizer does
the work. `FAILED_PRECONDITION` ("in use") is never returned: nothing blocks a delete here
(promote handles dependents).

`GroupControllerGetCapabilities` advertises `CREATE_DELETE_GET_VOLUME_GROUP_SNAPSHOT`;
`Identity.GetPluginCapabilities` advertises `GROUP_CONTROLLER_SERVICE`.

Out of scope for v1: pre-provisioned (static) group snapshots. `Create` leaves its CR in place
on a timeout, exactly like standalone `CreateSnapshot`; if the user abandons the request
before it ever succeeds, that CR is not cleaned up by the CO (not verified against the
upstream sidecar; same behaviour class as standalone).

### What upstream does on deletion (read from kubernetes-csi/external-snapshotter, 2026-10)

- Common controller, on deleting a `VolumeGroupSnapshot`: waits while any member
  `VolumeSnapshot` is used to restore a PVC; deletes the `VolumeGroupSnapshotContent`
  (policy `Delete`); deletes every member `VolumeSnapshot` directly; then removes its
  own finalizer. A member `VolumeSnapshot` cannot itself be deleted while its group
  exists.
- Sidecar: calls `DeleteVolumeGroupSnapshot` once with the group handle and the
  snapshot IDs from `status.volumeSnapshotInfoList` (the list returned at create).
  Member contents carry a group handle, so the sidecar does **not** call
  `DeleteSnapshot` for them.

### What Ceph-CSI does (read from ceph/ceph-csi, 2026-10)

No Kubernetes parent object. It removes its temporary RBD group snapshot right after
the child snapshots exist and keeps a journal record whose `VolumeMap` is the
authoritative child list; delete loads that record, deletes the stored children, then
deletes the record. The shared lesson: keep one authoritative member list and delete
from it, rather than discovering children by a lookup.

### Known limitation (accepted, no guard)

Between the atomic exec and the creation of the child CRs the raw snapshots exist without
a `ZfsSnapshot` CR. If the source PVC is deleted in that window nothing waits for it (D3 is
dropped, ADR-0041, and upstream adds no `pvc-as-source-protection` for group snapshots). The
delete destroys the unclaimed, clone-free raw snapshot `G` on the source before promoting
anything (ADR-0041), whatever the order of the source's standalone snapshots, so `G` is never
relocated onto another snapshot's backing clone.

The group is never provisioned (loud, safe). Before ADR-0041 a newer standalone snapshot's promote could instead strand `G` on a backing clone. Considered and rejected: making
the volume delete wait while a `ZfsGroupSnapshot` with that source is not yet provisioned.
Decision: no deletion guard (ADR-0041 also drops D3 and orders the cleanup so the raw snapshot is destroyed on the source in both cases); the window is very short, and a user who removes a source
volume mid-snapshot owns the result (ADR-0038, ADR-0040). Not run on a cluster.

### Consequences

- The earlier text about a parent with no finalizer, `SetControllerReference`
  cascade, a "Job"-style resource, `snapshotTakenAt`, and a child-deletion guard is
  superseded.
- ADR-0035's RPC-layer rejection of `DeleteSnapshot` for members stands (ADR-0039,
  revised 2026-10-07): RPC-layer refusal with `INVALID_ARGUMENT`; only the CRD-layer
  guard is dropped.
- "Never re-take" for a group is the same rule as for standalone snapshots:
  before `provisionedAt` a retry is harmless, after it nothing is created.

---

## ADR-0038 — `provisionedAt` freezes provisioning; Ready/Lost is observed but never acts (amends ADR-0034, ADR-0036, ADR-0037)

**Status:** Accepted (rule decided 2026-10-07; code to follow, see TODO.md) · **Scope:** `ZfsDataset`, `ZfsSnapshot`, and the future `ZfsGroupSnapshot` · **Amends:** ADR-0034 (rebuild proposal, `creationTime` re-read), ADR-0036, ADR-0037 (`creationTime` re-read on a transition into Ready).

### Context

ADR-0034 and ADR-0037 established "never recreate once provisioned". They still
left some reactions to a vanished primitive: `creationTime` was re-read whenever an
object went back to Ready, and a proposal existed to rebuild a missing backing
clone and `@restore-source` from the raw snapshot. Each of these needs a lookup of
the underlying primitive (and a promote can relocate snapshots, so a fixed path can
be wrong). Facts recorded once do not need a lookup.

### Decision

1. **`provisionedAt` has one general meaning:** the provisioning of this object has
   finished. Once it is set, the reconciler creates nothing, recreates nothing,
   rebuilds nothing, and re-reads no recorded fact (`creationTime`, group ID,
   context, ...). They were recorded once, and that is final.
2. **Changing the underlying ZFS primitives afterwards is not tolerated.** If a user
   renames, destroys or replaces them, the inconsistency is theirs to resolve by
   hand, including editing the recorded values if that matters to them. The driver
   does not try to repair it.
3. **Standalone snapshot:** a `@restore-source` that is missing after `provisionedAt`
   is never taken again. The rebuild-from-raw idea is dropped.
4. **`creationTime` is recorded once** when the object first becomes Ready. It is not
   re-read on a later transition into Ready (this supersedes the rule in ADR-0037 and
   the ADR-0034 amendment).
5. **Ready/Lost is still observed on every reconcile** and affects only
   `status.phase` and conditions. It never triggers a create, a rebuild, or a
   re-read. Observation of a missing primitive may flip Ready to Lost and back.
6. **Deletion is exempt.** Finalizer and delete paths always run, on provisioned
   objects too. "Does nothing" applies to provisioning only.
7. **Sources that go missing before `provisionedAt`** leave the object unfulfilled
   (`Error`/not Ready) until the source returns, then it can complete. This is plain
   eventual consistency, the same as a Pod that cannot be scheduled.

### Consequences

- The committed `reconcileSettled` still re-reads `creationTime` on a Lost to Ready
  transition and checks a fixed path for `@restore-source`. Both need changing
  (tracked in TODO.md). The fixed-path check can report a false `Lost` after a
  promote relocates `@restore-source`; with this rule that is a status inaccuracy
  only, because nothing acts on it. The cheap, correct way to locate the primitives
  is in [FUTURE_OPTMIZATIONS.md](../FUTURE_OPTMIZATIONS.md) (follow `origin` pointers).
- Per-object cost: no lookup of recorded facts, only the existence observation.

---

## ADR-0037 — A `ZfsDataset` is created once; after it has been `Ready`, a missing dataset becomes `Lost` and is never silently recreated (supersedes ADR-0026)

**Status:** Accepted and implemented (2026-09-29) · **Supersedes:** ADR-0026 · **Scope:** `internal/controller/zfsdataset_controller.go`, `api/v1alpha1` (dataset phase) · **Related:** ADR-0034 (same rule for snapshots), [runbooks.md](runbooks.md). · **Amended by ADR-0038: `creationTime` is recorded once, not re-read on a later transition into Ready**

### Context

ADR-0026 kept "recreate when absent" for datasets for one reason: destroying a
dataset on the host was called a supported way to reset a volume, and
`status.phase == Ready` could not tell a reset from data loss. Re-examined
alongside ADR-0034:

- The reset capability is not documented as a procedure anywhere except inside
  ADR-0026 itself (`runbooks.md` and `known-pitfalls.md` never mention it), and
  deleting and recreating the `ZfsDataset` object with the same spec gives the
  same empty volume by an explicit, visible route.
- The cost is a silent empty volume: an accidental `zfs destroy`, a pool restored
  or replicated only in part, and the rename window ADR-0026 itself records
  (a reconcile between `zfs rename` and the `spec.dataset` edit creates an empty
  orphan at the old path). In each case the workload starts on empty storage and
  nothing reports it.
- ADR-0034 already adopted the opposite rule for snapshots; keeping two rules
  for the same kind of primitive is an inconsistency without a remaining reason.

### Decision

- A `ZfsDataset` that has **never** been `Ready` is created from its spec, as today.
- Once it has been `Ready`, the reconciler **never creates it again**. If the
  dataset is not found on disk it sets phase `Lost` (`ReadyToUse`-equivalent
  false, clear message) and stops there.
- If the dataset reappears (moved back, pool re-imported) it returns to `Ready`.
  No parent or pool proof is required: nothing is created or destroyed, so a
  false `Lost` is self-healing (same reasoning as ADR-0034's amendment).
- Anyone who works on the underlying ZFS primitives owns cleaning up after
  themselves; the driver does not scan for or repair what it cannot know
  (trust boundary, `docs/volumegroupsnapshot-design.md`).
- A deliberate reset is: delete the `ZfsDataset` and create it again.

### Consequences

- The rename window no longer produces an empty orphan; the dataset reads `Lost`
  until the `spec.dataset` edit lands or the rename is reverted.
- The ADR-0026 statement "destroying a dataset on the host is a supported reset"
  no longer holds. `runbooks.md` and known-pitfalls #18 references must be
  checked for it when implementing.
- Implementation must audit the paths that assume a Ready dataset exists or can
  be recreated (zvol format-on-mount, NFS/NVMe export setup, restored and cloned
  datasets, `applyRootOwnership`), and the CSI `ControllerPublish`/`NodeStage`
  behaviour for a `Lost` dataset (fail fast, do not wait). Done.

### Implementation notes

- "Was it ever Ready" cannot be read from `status.phase` alone: an `Error` write
  (e.g. a failed resize, or a refused delete) replaces `Ready` and also blanks
  `status.path`, so a later reconcile would recreate. A single write-once
  `status.provisionedAt` — when the object was first observed `Ready` — is the
  marker: non-nil means provisioned, independent of any later phase, and it is
  never overwritten. It is deliberately *not* the ZFS creation time: that is a
  separate `status.creationTime`, re-read on every transition into `Ready` (from `Pending`, `Error` or `Lost`) and never on a steady-state reconcile — reconciles run about every 30s per object because the discovery agent rewrites `ZfsPool.status.lastUpdated` every poll, so a per-reconcile read would be pure added load (already present on `ZfsSnapshot`,
  added to `ZfsDataset`). A `creationTime` later than `provisionedAt` shows the
  object was replaced after we first saw it; earlier shows it was adopted.
  Nothing acts on that comparison yet.
- Migration: objects that predate the field are recognised by phase
  (`Ready`/`Lost`) and backfilled on their next reconcile (`provisionedAt` from the Ready condition's `lastTransitionTime`, else now). That phase fallback is
  temporary and is removed once every object carries `provisionedAt` — see
  `TODO.md`. The CRD must be applied before the workload is upgraded (README,
  "CRD management & upgrades"), or the API server prunes the new field.
- `checkPendingCloneDependents` (D21) no longer waits for a *provisioned*
  dependent that is missing: it is `Lost`, will never be created, and waiting
  would block the source's delete forever.
- The CSI create wait and `NodePublishVolume`/volume-stats resolution fail fast
  on `Lost`; unpublish/unstage are unaffected so pods can still be cleaned up.
- Deleting a `Lost` dataset works: `zfs destroy` treats "does not exist" as success.

---

## ADR-0036 — A `ZfsSnapshot`'s reported `creation_time` is read from the raw snapshot itself, not its later backing-clone self-snapshot

**Status:** Accepted (implemented) · **Scope:** `internal/controller/zfssnapshot_controller.go` (`reconcileBackingClone`'s `snapshotCreationTime` call site) · **Related:** ADR-0005/ADR-0008 (snapshot lifecycle), `docs/volumegroupsnapshot-design.md`. · **Amended by ADR-0038: recorded once, never re-read**

### Context

`reconcileBackingClone` calls `snapshotCreationTime(ctx, r.ZFS, restoreSourceFull)` —
reading the ZFS `creation` property off the backing clone's `@restore-source`
self-snapshot, which is taken strictly *after* the raw origin snapshot, at
whatever later reconcile actually gets around to materializing the backing
clone. For a standalone `ZfsSnapshot` this reports a technically-wrong (later)
instant as the snapshot's creation time. For a `ZfsGroupSnapshot`'s
members this was previously documented in `volumegroupsnapshot-design.md` as a
"known, accepted cosmetic nuance," because each member's backing clone (and
thus its own restore-source timestamp) is created independently, so members'
*reported* timestamps could visibly differ even though their actual
data-consistency point — the one shared, atomic raw snapshot — is identical.

Verified directly against OpenZFS (`module/zfs/dsl_dataset.c:1219`, the
sync-context function that materializes a new dataset object):
`dsphys->ds_creation_time = gethrestime_sec();` — set once per dataset object,
at sync time, independently for each snapshot in a batch; it is not copied from
one shared value. For a single atomic multi-name `zfs snapshot` call (every
member created within the same txg/sync pass), each member's `gethrestime_sec()`
call happens microseconds apart, so in every realistic case they read back as
identical (`creation`'s resolution is whole seconds) — but this is **not** a
hard, code-enforced guarantee for an arbitrarily large batch or an unusually
slow sync. The actual, code-enforced same-instant guarantee is the shared txg
(`ds_creation_txg`), not this wall-clock display property. This is worth
stating precisely: an earlier note (`vgs-group-controller` todo) described the
raw snapshot's `creation` value as "provably identical across all members,
same txg" — that overstates it, and is corrected by this ADR.

### Decision

Change the call site to `snapshotCreationTime(ctx, r.ZFS, rawFull)` (the raw
origin snapshot, already in scope at that call site) instead of
`restoreSourceFull`. This is strictly more accurate for the standalone case,
and fixes the previously-"accepted cosmetic nuance" for group members at the
source — in the overwhelming common case — without adding any new mechanism,
since every member already independently reads the correct, shared-txg-derived
property once this changes. The CSI spec's `creation_time` field remains a
best-effort, whole-second wall-clock value either way; this fix does not, and
cannot, turn it into a byte-for-byte cross-member guarantee — only the
underlying txg carries that guarantee, and nothing CSI-facing reads the txg
directly.

### Alternatives considered

- **Force group members' `Status.CreationTime` to be copied verbatim from the
  parent's own captured value**, rather than each member independently reading
  its own raw snapshot's `creation` property. Rejected: unnecessary complexity
  — since all members already read the same underlying, already-correct
  property independently, forcing a copy buys nothing except in the
  vanishingly rare case of a sync pass straddling a one-second wall-clock
  boundary, which this display-only field does not warrant defending against.

### Consequences

- One-line change at `reconcileBackingClone`'s call site.
- `volumegroupsnapshot-design.md`'s "Known, accepted cosmetic nuance" section
  is superseded — the nuance is fixed at the source rather than merely
  documented as acceptable, with the txg-vs-wall-clock caveat now stated
  precisely instead of implied.
- Applies uniformly to standalone and group-member `ZfsSnapshot`s, since both
  go through the same `reconcileBackingClone`.

---

## ADR-0035 — The CSI spec's `group_snapshot_id` deletion rule is an RPC-level contract, not a Kubernetes-CRD-level one; the CRD-layer group-liveness guard is deferred

**Status:** Accepted (design phase, not yet implemented) · **Scope:** `internal/controller/zfssnapshot_controller.go` (no change made by this ADR — this is a scope narrowing), `internal/csi/` (RPC-layer rejection only) · **Related:** `docs/volumegroupsnapshot-design.md`, `docs/lifecycle-protection-matrix.md` §5.12/§6.3. · **Partly superseded by ADR-0039: the CRD-layer guard is dropped, not just deferred; the `DeleteSnapshot` RPC still refuses group members (INVALID_ARGUMENT)**

### Context

A correction found during a review pass. `spec@v1.11.0/spec.md:2045-2048`:

> The CO SHALL NOT call this RPC [`DeleteSnapshot`] with a snapshot for which
> SP provided a non-empty `group_snapshot_id` field at creation time... The SP
> MAY refuse to delete such snapshots **with this RPC call** and return an
> error instead. For such snapshots SP MUST delete the entire snapshot group
> via a `DeleteVolumeGroupSnapshotRequest` call.

This clause is scoped entirely to the `DeleteSnapshot` RPC. The spec has no
concept of how a plugin represents its own internal state — CRDs, files, a
database, anything — and says nothing about defending that representation
against being manipulated directly and out-of-band. A direct
`kubectl delete zfssnapshot <group-member>`, bypassing our own RPC layer
entirely, is not something the spec describes or requires us to defend
against — it is the same category of "internal implementation tampered with
directly" case already covered by this driver's broader trust-boundary
decision (`docs/lifecycle-protection-matrix.md` §5.12/§6.3;
`volumegroupsnapshot-design.md`'s trust-boundary section).

An earlier pass over the VolumeGroupSnapshot design mislabeled a proposed
CRD-layer guard — `ZfsSnapshotReconciler.reconcileDelete` `Get()`s the parent
`ZfsGroupSnapshot` and refuses to proceed if it still exists — as "spec
conformance," presented alongside the RPC-layer rejection as if both were
equally mandated. That was wrong; only the RPC-layer rejection is.

### Decision

Implement **only** the RPC-layer rejection in v1:
`ControllerServer.DeleteSnapshot` rejects (`codes.InvalidArgument`) any
`ZfsSnapshot` with non-empty `Spec.GroupSnapshotID`. The CRD-layer guard is
**deferred** — not implemented in v1, left as optional future work. Reasoning:

- It is not required by anything — not the spec, not correctness, not the
  group's core same-instant guarantee (which is enforced entirely by the one
  atomic multi-name `zfs snapshot` exec at creation time; nothing about
  deletion ordering threatens it).
- Adding it for exactly this one relation (`ZfsSnapshot` → `ZfsGroupSnapshot`)
  while leaving every structurally identical relation elsewhere
  (`ZfsSnapshot` → `ZfsDataset`, `ZfsDataset` → `PersistentVolume`, ...)
  undefended creates an arbitrary asymmetry — the same "false sense of
  completeness" argument already used to justify not chasing the
  `VolumeSnapshotContent`-watch gap applies here too.
- It only ever matters for a direct, out-of-band `kubectl` bypass — a scenario
  already explicitly out of scope everywhere else in this driver.
- Nothing about deferring it forecloses adding it later: it needs no new
  field (`GroupSnapshotID` already exists for the RPC-layer check) and
  conflicts with nothing else in this design.

### Alternatives considered

- **Implement both layers now**, as originally drafted. Rejected per the
  reasoning above.
- **Implement the guard for every analogous relation**, for full consistency
  (`ZfsSnapshot`↔`ZfsDataset`, etc.). Rejected as disproportionate scope for a
  guard that would only protect against something already explicitly outside
  this driver's defended trust boundary everywhere else.

### Consequences

- `ZfsSnapshotReconciler.reconcileDelete` for a group-member `ZfsSnapshot`
  remains completely unmodified by the VolumeGroupSnapshot feature — this
  reinstates the original "fully reused, zero behavior change" claim for that
  reconciler.
- A direct `kubectl delete zfssnapshot <group-member>` proceeds and destroys
  its own primitives exactly like a standalone delete would (the ADR-0034
  ratchet still applies — that is a separate, unrelated concern), leaving the
  parent `ZfsGroupSnapshot` referencing a child it no longer owns. This
  is accepted, and matches the shape of every other CRD trust-boundary gap
  already documented.

---

## ADR-0034 — A `ZfsSnapshot` never re-creates its ZFS primitives once `Ready`; a vanished primitive becomes an observed `Lost` phase, not a silent recreate

**Status:** Accepted (implemented; a Lost snapshot fails the CSI create wait) · **Scope:** `internal/controller/zfssnapshot_controller.go` (`Reconcile`, lines ~137-148), `api/v1alpha1/zfssnapshot_types.go` (new phase constant) · **Related:** ADR-0026 (contrast), `docs/volumegroupsnapshot-design.md`. · **Amended by ADR-0038: no rebuild of `@restore-source` and no `creationTime` re-read after provisioning; Lost is observed only**

### Context

Found while re-verifying deletion-protection claims for the VolumeGroupSnapshot
design, not while looking for it. `ZfsSnapshotReconciler.Reconcile`'s
"idempotent create" step (lines ~137-148) checks whether the raw ZFS snapshot
exists and, if not, runs `zfs snapshot` — unconditionally, on every reconcile,
with no gate on `Status.Phase`. This is the exact same pattern ADR-0026
deliberately chose for `ZfsDataset` ("a dataset that disappears is
recreated") — but `ZfsSnapshot` is not a standing declaration of desired
state the way a dataset is. A snapshot's entire purpose is to be an unchanging
record of one specific instant. There is no supported "reset" operation for a
snapshot, unlike a dataset (where destroying it on the host and letting the
agent rebuild it empty from spec is an intentional, documented capability,
ADR-0026). Recreating a snapshot after its underlying `zfs snapshot` was
destroyed — by hand, or lost with the pool and only partially restored, or any
other drift — does not restore the same data; it silently fabricates a
brand-new artifact at the *current* txg, under the same object identity, and
(once the reconciler re-affirms `Ready`) the same apparent status. Any consumer
that already trusts this snapshot as "data as of time T" — a restored PVC, a
`VolumeSnapshotContent`, and above all a sibling `ZfsSnapshot` in the same
`ZfsGroupSnapshot` whose entire value proposition depends on every
member having been cut from the identical instant — is left trusting stale
identity over silently-substituted content.

This is a strictly worse failure mode than the one ADR-0026 accepts for
datasets. ADR-0026's own reasoning for rejecting a "refuse once Ready" guard
was that `status.phase == Ready` "is a poor proxy for 'data existed': it is
equally true in the seconds after a deliberate reset" — i.e. there is a real,
supported, legitimate operation (a dataset reset) that the guard cannot
distinguish from actual data loss, so the guard is rejected as removing a
useful capability. For `ZfsSnapshot` that ambiguity does not exist: there is no
legitimate "reset a snapshot" operation to protect. Every case where a
`ZfsSnapshot`'s primitives vanish after `Ready` is drift or tampering, never a
supported workflow — so ADR-0026's justification for "recreate" does not carry
over.

### Decision

Once a `ZfsSnapshot` reaches `Status.Phase == Ready`, the reconciler must never
again attempt to (re-)create the raw ZFS snapshot, the backing clone, or its
`@restore-source` self-snapshot. On every subsequent reconcile, if any of these
is found missing, transition to a new terminal phase (placeholder name
`SnapshotPhaseLost`), set `ReadyToUse: false`, and surface a clear
message/event identifying which primitive is missing. This is a one-way
ratchet — the same shape as `SourceType`'s CEL immutability elsewhere in this
CRD (D24), applied to reconciler behavior instead of a field.

This applies identically, and even more critically, to the new
`ZfsGroupSnapshot`'s own group-creation step (tracked under
`vgs-group-controller`): once the parent's `Status` shows the shared atomic
`zfs snapshot` exec has succeeded once, the reconciler must never re-issue it —
even for the subset of members whose raw snapshot has since vanished — because
re-issuing it for even one member would silently mint a *new* cross-member
instant that no longer matches the group's other, unaffected members. That is
exactly the corruption this entire feature exists to prevent, so this
invariant is non-negotiable for the group case even though it is "merely" a
correctness hardening for the standalone case.

### Alternatives considered

- **Recreate, matching ADR-0026.** Rejected: explained above — no legitimate
  "reset" case exists for a point-in-time record, so the ambiguity ADR-0026
  relies on to justify recreation is absent here.
- **Detect drift but do nothing (leave `Status` stale, just skip).** Rejected:
  a silently stale `Status.Phase: Ready` pointing at nothing is worse than an
  explicit `Lost` phase — an operator, or a restore attempt, needs to be able
  to discover this without independently auditing ZFS.

### Consequences

- New `SnapshotPhaseLost` phase (exact name TBD at implementation time) added
  to the CRD's phase enum; `readyToUse` stays `false` once reached.
- A `ZfsSnapshot` that reaches `Lost` never self-heals; recovery, if any, is an
  operator decision (recreate the CR, redo the original `CreateSnapshot` call
  from a still-valid source), never automatic.
- This is a real fix to existing code
  (`internal/controller/zfssnapshot_controller.go`'s `Reconcile`), independent
  of and prerequisite to the VolumeGroupSnapshot feature — it protects every
  standalone snapshot in the cluster today, not just future group members —
  queued as its own todo, sequenced before or alongside the group work.

---

### Amendment — `Lost` is an observation, not a terminal state

The first implementation made `Lost` sticky. That was wrong: never *creating*
anything is what protects the instant; a primitive that reappears (dataset moved
away and back, pool re-imported) is the original snapshot. The rule is
therefore just: `@restore-source` missing on disk → `Lost`; present again →
`Ready`, with `creationTime` re-read from the raw snapshot (kept as-is if a
promote relocated it and it cannot be found). A `Lost` snapshot is re-observed
every minute.

No proof that the pool or a parent dataset is present is required. libzfs
reports a not-imported pool as "dataset does not exist", so an exported pool
briefly reads as `Lost` — harmless, because nothing is destroyed or re-created
and it returns to `Ready` on import. Anyone working on the underlying ZFS
primitives owns the consequences, consistent with the trust boundary in
`docs/volumegroupsnapshot-design.md`.

### Amendment — `provisionedAt` is the "never recreate" marker

The gate is not the phase (an `Error` write would otherwise let a later reconcile
recreate) but a write-once `status.provisionedAt`, stamped when the snapshot
first becomes `Ready`; non-nil means its primitives are never created again.
`status.creationTime` is separate: the raw snapshot's ZFS creation time, read on
every transition into `Ready` (first Ready, `Lost` → `Ready`, legacy backfill)
and never on a steady-state reconcile. `creationTime` later than `provisionedAt`
means the snapshot was replaced; nothing acts on that yet. Legacy `Ready` /
`Lost` objects are recognised by phase and backfilled — a temporary fallback
tracked in `TODO.md`. Same design and rationale as ADR-0037, which has the full
account. Note: the body above still says the loss phase is "terminal"; the
amendment above supersedes that.


## ADR-0033 — Local dataset bind-mount needs the source path in-container; prefer a scoped `HostToContainer` volume over enabling `csiNode.hostExec`

**Status:** Accepted, implemented · **Scope:** `charts/simple-zfs-csi/values.yaml` (`csiNode.datasetMountRoot`), `charts/simple-zfs-csi/templates/csi-node-daemonset.yaml`. No Go code changes.

### Context

ADR-0031 Phase 2's local dataset passthrough calls `BindMountDir(sourcePath,
targetPath, ...)` (`internal/csi/node.go`'s `publishLocalDataset`), which
shells out to a plain `mount -o bind <sourcePath> <targetPath>`
(`internal/csi/mount.go`). `sourcePath` is the dataset's actual host ZFS
mountpoint (`ZfsDataset.status.path`, e.g.
`/var/mnt/spinning-archive/k8s/backup-tier/csi-vol-...`).

Neither the design doc nor the implementation ever wired this path into the
`csi-node` container — unlike `toolbox`, which has always had an explicit
`datasetMountRoot` volume for browsing. This was a genuine gap, not a
documented, deliberate deferral: `local-passthrough-redesign.md` doesn't
mention it. It surfaced on a live cluster as soon as a RWO NFS-protocol
volume's consuming pod first tried to mount on the pool's own node: `mount`
failed with `special device ... does not exist`, because `sourcePath` simply
doesn't resolve inside the `csi-node` container's own mount namespace.

The obvious-looking fix — set `csiNode.hostExec.enabled: true` — works (it
already did, live), because `nsenter`-mode host-exec runs `mount` directly in
the host's own mount namespace, where `sourcePath` obviously resolves. But
this is a broader change than the bind-mount actually needs:

* It adds `hostPID: true` to the whole pod (see the DaemonSet template's
  conditional), giving `csi-node` visibility into every process on the host
  (PIDs, cmdlines, `/proc/<pid>`), not just its own — a real widening of
  blast radius, distinct from (and additional to) the `privileged: true` it
  already runs with.
* It reroutes *every* mount/nvme call this component makes — `MountNFS`,
  `FormatAndMount`, `NVMeConnect`, etc. — through `nsenter`, even though only
  the new bind-mount path actually needs host-namespace access; the in-image
  `nfs-common`/`nvme-cli` tools were always sufficient for the others.

### Decision

Add `csiNode.datasetMountRoot` (mirrors `toolbox.datasetMountRoot`): an
optional hostPath volume mounted into `csi-node` at the *same* path, with
`HostToContainer` propagation — not `Bidirectional`. This is sufficient
because of where the new mount is actually born: `mount --bind SRC DST`
creates its new mount entry at `DST`, cloned from whatever `SRC` currently is;
`SRC`'s own propagation setting is irrelevant to that operation, it only needs
to *resolve* in the caller's mount namespace. `DST` here is always
`pods-mount-dir` (`$kubeletDir/pods`), which the chart already mounts
`Bidirectional` unconditionally — so the new bind-mount reaches kubelet/the
host exactly the same way every other mount this driver creates already does.
No `hostPID`, no `nsenter`, no behavior change for NFS/NVMe-oF.

With this volume set (recommended: the pool's mount root's parent, e.g.
`/var/mnt`, same rationale/Talos `extraMounts` split as
`toolbox.datasetMountRoot`'s docstring), `hostExec` does not need to be
enabled on `csiNode` at all for local passthrough to work.

> **Correction (2026-11, ADR-0046):** no `extraMounts` "split" is needed for
> `/var/mnt`. The hostPath source is resolved in containerd's namespace, where
> `/var/mnt` and its pool mounts are visible (host or sandbox, both shared).

`hostExec.enabled: true` remains available and correct for operators who
already need it for other reasons, or who prefer one mechanism over two — this
ADR adds a narrower alternative, it does not remove the broader one.

### Consequences

* `csiNode.datasetMountRoot` defaults to `""` (disabled), matching
  `toolbox.datasetMountRoot`'s existing default — no behavior change for
  deployments that don't use local passthrough, or that already have
  `hostExec` enabled.
* Deployments adopting ADR-0031 Phase 2 (dataset bind-mount passthrough) on a
  node where `csi-node` cannot otherwise see the pool's host mountpoint (e.g.
  Talos, where kubelet has its own isolated mount namespace) must set
  **either** `csiNode.datasetMountRoot` **or** `csiNode.hostExec.enabled:
  true` — the chart does not fail loudly if neither is set; the bind-mount
  simply fails at publish time with kubelet-visible `special device ... does
  not exist`. See known-pitfalls.md class 23.
* No Go code changes were needed: `BindMountDir`/`m.run` already just execs
  `mount` with the raw source/target paths when host-exec is disabled: the
  fix is entirely a chart-level volume/mount addition.

---

## ADR-0032 — `NetworkExport` gets a finalizer so a delete during exporter-pod downtime is not lost

**Status:** Accepted, implemented · **Scope:** `internal/controller/common.go`, `internal/controller/nfs_controller.go`, `internal/controller/nvmeof_controller.go`, `charts/simple-zfs-csi/templates/rbac.yaml`.

### Context

The per-node `NFSReconciler`/`NVMeoFReconciler` each converge host state (an
`/etc/exports` line, an nvmet configfs subsystem) by fully re-rendering from
every currently-live `NetworkExport` owned by their node on each reconcile
(`listOwnedExports`, which already excludes anything with a
`DeletionTimestamp` set). This "declarative resync" is correct as long as
*some* reconcile actually fires after a `NetworkExport` is deleted.

`NetworkExport` previously had no finalizer, so deletion was immediate: the
object was removed from etcd as soon as its owning `ZfsShare` was deleted (via
owner-reference garbage collection). controller-runtime's startup behavior
only emits one "Add" event per object still present in its initial List — if
the *last* `NetworkExport` for a node was deleted from etcd while that node's
exporter pod was down, there is nothing left to List for that node once it
restarts, so no reconcile ever fires again and the stale host-side export can
persist indefinitely. A periodic cache resync would not help either, since it
can only re-trigger work for objects still present in the informer's cache —
if the object is truly gone there is nothing to resync from.

### Decisions

* Added `networkExportFinalizer` (`internal/controller/common.go`), following
  the exact same pattern already used for `ZfsDataset`, `ZfsSnapshot`, and
  `ZfsShareAttachRequest`: real cleanup runs first, the finalizer is removed
  only after it succeeds.
* `NFSReconciler.Reconcile`/`NVMeoFReconciler.Reconcile` now: add the
  finalizer on first sight of a `NetworkExport`; on deletion, re-render the
  node's exports (which already excludes the object being deleted) *before*
  removing the finalizer.
* Net effect: the API server keeps a `NetworkExport` present (Terminating,
  `DeletionTimestamp` set, but not actually removed) until its own exporter
  reconciler has explicitly acknowledged and rendered around its removal. Even
  a pod that was down at the moment of deletion will still see the object on
  its next startup List — because it isn't actually gone yet — closing the
  gap immediately and without any staleness window.
* Rejected a wall-clock ticker/periodic-full-resync alternative (which was
  implemented and then reverted during this work) for consistency: no other
  reconciler in this codebase uses a bare timer-driven resync, and the
  finalizer is strictly more precise (event-driven, no polling interval to
  tune) for this specific gap.
* `charts/simple-zfs-csi/templates/rbac.yaml` (hand-authored, not
  controller-gen-generated) needed `update`/`patch` added for `networkexports`
  on the shared nfs/nvmeof `ClusterRole`, since adding/removing a finalizer
  requires updating the object itself, not just its `/status` subresource.

### Consequences

* `ZfsShare`'s child `NetworkExport` is still garbage-collected via its owner
  reference (`zfsshare_controller.go` does not itself need a finalizer), but
  the cascade is no longer instantaneous — it completes only once the owning
  node's exporter has rendered the removal. This is a deliberate trade: a
  short-lived Terminating state in exchange for guaranteed convergence.
* No new periodic/ticker machinery was introduced, keeping this fix
  consistent with every other reconciler in the project.

---

## ADR-0031 — Node-local passthrough: bypass NVMe-oF entirely when the workload and the pool share a node

**Status:** Accepted, Phase 1 + Phase 2 implemented (2026-08-08) · **Scope:** `internal/csi/{node,mount}.go`, `internal/controller/zfsshareattachrequest_controller.go` · **Related:** [local-passthrough-redesign.md](local-passthrough-redesign.md).

### Context

Every zvol attach today loops back through NVMe-oF even when the consuming
pod runs on the same node that hosts the pool — on a single-node deployment
that is true for *every* attach, unconditionally. Stacking NVMe-over-TCP and
ZFS on top of each other for what is physically local disk I/O produces real,
measured overhead and was implicated in a boot-time race between the NVMe-oF
initiator and target sides observed on a live cluster.

Both pieces of routing data this decision needs already exist:
`ZfsPool.status.currentNode` (the pool's home node) and the requesting node ID
(already threaded through `ControllerPublishVolume`/`NodePublishVolume`). No
new CRD field is required — see "Rejected alternatives" for two designs that
were tried first and backed out.

### Decision

**Node plugin (`internal/csi/node.go`):** `NodePublishVolume` and
`NodeExpandVolume` compare the requesting node against
`ZfsPool.status.currentNode` on every call (`isLocalToPool`, re-evaluated live,
never cached — consistent with ADR-0021). When they match, the zvol is
mounted/resized straight from `ZfsDataset.status.path` — no `nvme connect`, no
`NetworkExport` lookup, no DH-CHAP, no network hop at all.

**Attach-request aggregator (`internal/controller/zfsshareattachrequest_controller.go`):**
zvols are single-node (class 7), so `reconcileVolume` already resolves exactly
one winning attach node (`oldestAttachNode`). It now also resolves that
volume's `ZfsPool` and compares its `CurrentNode` against the winner. When
they match, **no `ZfsShare` is created at all** (an existing one, e.g. from
before a pool moved, is deleted, along with any per-attach DH-CHAP secret) —
the attach request is marked `Ready` directly, with nothing to wait on. A new
`Watches(&ZfsPool{}, ...)` (`requestsForPool`) re-triggers this decision when a
pool migrates, so a local attach whose pool moves away correctly falls back to
a real `ZfsShare`/`NetworkExport` on the next reconcile — no new RBAC needed,
since the aggregator and the two other reconcilers that already read
`ZfsPool` all run under one `operator` ClusterRole.

### Rejected alternatives

- **Store the winning node on a new `ZfsShareSpec.AttachedNode` field, read by
  the `ZfsShare`→`NetworkExport` translator.** Implemented first, then
  reverted. Two problems: (1) it needlessly duplicated a fact recoverable from
  data already in the spec (see the next rejected alternative), and (2) more
  importantly, it let a `ZfsShare` object exist while silently producing no
  `NetworkExport` — breaking the invariant that a `ZfsShare`'s existence means
  "this is exported over the network." That invariant violation, not the
  extra field, is why this alternative was rejected outright rather than kept
  as a cheaper variant.
- **Keep the field-free idea, but still let the translator decide (by
  recomputing the per-attach host NQN via `nvmeauth.HostIdentity` and checking
  it against `NVMeoF.AllowedHosts`).** Avoided the CRD field, but kept the same
  invariant violation as above — a `ZfsShare` could still exist and do
  nothing. Rejected for the same reason once the invariant question was
  raised, independent of whether a field was involved.
- **Accepted design: the aggregator decides *before* creating anything.**
  Mirrors a pattern the aggregator already has ("no attach requests left →
  delete the `ZfsShare`"): "the sole attach is local → never create the
  `ZfsShare`" is the same shape of decision, made by the same component, using
  data it already resolves (`ZfsPool`) for exactly this purpose.

### Consequences

- A `ZfsShare` object's existence now reliably means "this volume is exported
  over the network" — true unconditionally, not "true unless it happens to be
  local," in both the CSI-driven and manually-authored `ZfsShare` workflows.
- `nvmeof-controller` never touches `nvmet`/configfs for a fully local attach,
  and no per-attach DH-CHAP `Secret` is created for one either (both were
  wasted-but-harmless side effects of the earlier, rejected designs).
- The aggregator gained a `ZfsPool` `Get` + a new `Watches` for migration
  correctness — a small, well-precedented addition (the translator already
  had the equivalent `sharesForPool` watch for the same reason).
- **Phase 2 (dataset/NFS passthrough) also done, RWO only.** Same
  aggregator-decides principle, but restricted to single-node access modes
  (`ZfsShareAttachRequestSpec.SingleNode`, set by `ControllerPublishVolume`
  from the PVC's `VolumeCapability`): the aggregator picks the winning node the
  same way NVMe-oF does (`oldestAttachNode`), and only skips the `ZfsShare` when
  that winner is the pool's own node. `publishLocalDataset` in the node plugin
  bind-mounts `ZfsDataset.Status.Path`, with a
  `context=container_file_t:s0` SELinux override applied only when the kernel
  has SELinux compiled in (`selinuxActive()` checks `/sys/fs/selinux/enforce`
  at runtime, avoiding `EINVAL` on kernels without it). **RWX volumes never use
  local passthrough**, regardless of locality: a pod migrating off the pool's
  node while other RWX pods are already bind-mounted would leave the same
  directory served through two different file-locking domains (BSD `flock()`
  as seen by the local bind-mount vs. NFS's `fcntl()`-translated locks as seen
  by everyone else) at once, which the kernel does not reconcile — see
  [future-work.md](future-work.md#mixed-localnfs-mounts-for-rwx-volumes-rejectedpostponed)
  for the full analysis of why this was considered and rejected/postponed.

---

## ADR-0030 — The backing clone is a ZFS clone, not a Kubernetes object

**Superseded in part by [ADR-0042](#adr-0042--snapshot-delete-strategy-d-mark-with-destroy--d-promote-clones-off-destroy-the-empty-backing-clone):** `@restore-source` and its handling no longer exist.

**Status:** Accepted (2026-08-07) · **Scope:** `internal/controller/{zfssnapshot_controller,promote}.go`, `internal/csi/{clone,snapshot}.go`, chart RBAC, README · **Supersedes:** D15, D26, D27 · **Related:** [snapshot-lifecycle-redesign.md](snapshot-lifecycle-redesign.md) §10.

### Context

Every snapshot is backed by a clone of its raw snapshot, which restores clone
from. D15 made that backing clone a `ZfsDataset` **object**, authored by
`ZfsSnapshotReconciler` — a node-tier component.

That was the project's only violation of the two-tier ownership rule (the control
plane declares what should exist, node agents make it so, and nothing in the node
tier authors objects). It was not a cosmetic complaint:

- It forced `create`/`delete` on `zfsdatasets` into the **discovery** role,
  letting a node author an object carrying an arbitrary `poolGUID` and so induce
  a *different* node's agent to act on a pool it does not host.
- It produced the 2026-08-03 review's only **Blocker** (F1).

D26 documented the exception; D27 proposed relocating authoring to the operator.
Both accepted the object and tried to make its ownership tolerable.

**D15's sole justification had already dissolved.** It made the backing clone an
object to reuse `ZfsDatasetReconciler`'s clone-creation and promote-then-destroy
logic. [ADR-0020](design-decisions.md) turned that logic into free functions
(`detachAndCleanSnapshots`, `detachSnapshotClones`, `assertKnownDatasets`,
`assertDriverSnapshot`), and `ZfsSnapshotReconciler` already called one of them
for D19. The sharing now comes from sharing a *function*; the object no longer
delivers it. The remaining "reuse" was one line: `r.ZFS.Clone(...)`.

A second D15 premise was also void: it ordered teardown as "delete the object,
wait for it to be gone, then clean the raw snapshot" because the two could not
coexist. D19 replaced "require dependents gone" with "promote dependents away",
which dissolves that constraint.

### Options weighed

- **Keep the object, move authoring to the operator (D27).** Rejected: it pays
  three costs — a new cross-tier readiness contract, a two-component delete
  handshake, and a new availability coupling to the operator — all to preserve an
  object whose only justification had already gone.
- **Keep the object, document the exception (D26).** That is the status quo, and
  it is what produced F1.
- **Stop making it an object.** Accepted.

### Decision

The backing clone becomes what it always was in substance: an implementation
detail of a snapshot, created and destroyed by the reconciler that owns
snapshots, exactly as the raw snapshot and `@restore-source` already were.

- **Create:** `zfs snapshot` → `zfs clone` → `zfs snapshot @restore-source`, all
  in `ZfsSnapshotReconciler`. Each step is already idempotent, so the reconcile
  is naturally resumable.
- **Delete:** the shared helpers directly, then `zfs destroy`. No `client.Delete`,
  no `RequeueAfter` polling handshake, one finalizer instead of two.
- **Restore:** the CSI controller derives the backing path
  (`path.Join(path.Dir(sourceDataset), snap.Spec.SnapshotName)`) instead of
  reading it off an object, and the "is it being torn down?" precondition becomes
  a check on the `ZfsSnapshot`'s own `deletionTimestamp` — more direct than the
  indirection it replaces.
- **Delete source volume:** unchanged. `detachAndCleanSnapshots` still finds the
  backing clone through the `clones` property and promotes it away.

### Consequences

- **The two-tier ownership rule holds without exception.** Nothing in the node
  tier authors objects.
- **The discovery role loses `create`/`delete` on `zfsdatasets`**, closing the
  path by which a node could act on a pool it does not host, and with it the
  `zfssnapshots/finalizers` rule that existed only for the backing clone's
  `blockOwnerDeletion` ownerReference. Markers and chart were re-checked against
  each other after the narrowing.
- **F7's `checkOwningSnapshotLive` guard is deleted** — nobody can `kubectl
  delete` an object that does not exist. `assertDriverSnapshot`'s "a live
  `ZfsSnapshot` still claims this" check carries the remaining weight.
- **`kubectl get zfsdataset csi-snap-<uuid>` stops working.** The backing clone is
  no longer visible through the API; its existence is implied by the
  `ZfsSnapshot` being Ready, and `zfs list` shows it on the host. If something
  outside the repo ever needs it, the cheap answer is to expose the path on
  `ZfsSnapshot.status` — derived and read-only — rather than reintroducing an
  object.
- **It reverses D15**, recorded here rather than quietly dropped.
- **Migration: none.** Verified before starting: zero `ZfsSnapshot` objects and
  zero backing-clone `ZfsDataset`s exist on the target cluster.
- Net −252/+170 lines. The F2a–F2d regressions still pass unchanged, which is the
  property that mattered most: this changes where the backing clone *lives*, not
  how the delete path reasons about the clone graph.

---

## ADR-0029 — `DeleteVolume` reports success only when the volume is actually gone

**Status:** Accepted (2026-08-06) · **Scope:** `internal/csi/controller.go`, `internal/controller/zfsdataset_controller.go`, `api/v1alpha1/zfsdataset_types.go` · **Related:** [lifecycle-protection-matrix.md](lifecycle-protection-matrix.md) §6.2, [known-pitfalls.md](known-pitfalls.md) #20.

### Context

`DeleteVolume` was fire-and-forget: it issued `Delete` on the `ZfsDataset` and
returned `OK` without reading back whether the node agent accepted it.

The agent can refuse a destroy, and two of those refusals are **permanent** until
a human intervenes. Both were reproduced by execution:

| Trigger | Guard | Error |
| --- | --- | --- |
| A snapshot on the PVC's dataset the driver did not create | `assertDriverSnapshot` (D18) | `snapshot "tank/k8s/pvc-1@auto-2026-08-06-0300" was not created by this driver; refusing to destroy it` |
| A clone of one of our snapshots with no `ZfsDataset` behind it | `assertKnownDatasets` (D18) | `... is cloned by "tank/k8s/hand-made-clone", which is not a known ZfsDataset on this pool` |

Both refusals are correct — refusing beats destroying state the driver does not
own. The defect was in the reporting. `OK` made external-provisioner delete the
PV, so the volume vanished from the user's view while the `ZfsDataset` stayed
`Terminating` indefinitely; nothing retried, because the CO had been told the
operation succeeded; and the reason existed only in node-agent logs.

The first trigger is not hypothetical for this deployment: periodic snapshots
from a replication or auto-snapshot tool feeding the `zfs send -R` workflow
(§2.5) land on exactly those datasets with exactly those names.

Note this is **not** the CSI snapshot clause that originally motivated §6.2 —
[ADR-0027](design-decisions.md) retired that. This is the general contract:
`DeleteVolume` returning `OK` asserts the volume is deprovisioned.

### Options weighed

- **Keep fire-and-forget, surface the refusal on `status` only.** Rejected: the PV
  is already gone by then, so there is no object left for a user to inspect.
- **Return `OK` but requeue internally forever.** That is today's behaviour, and
  it is what produced a silent leak.
- **Block until the outcome is known.** Accepted.

### Decision

Two halves.

1. **The agent records the refusal.** On a `beforeDestroy` error the delete path
   writes `status.phase=Error` plus a `Ready=False` condition with reason
   `DeleteBlocked` and the refusal as its message. The write is best-effort so a
   failed status update cannot mask the refusal itself. The reason constant lives
   in `api/v1alpha1` so the two components cannot drift on a string literal.
2. **`DeleteVolume` waits.** `waitVolumeGone` polls until the object is gone
   (`OK`), a `DeleteBlocked` condition appears (`FAILED_PRECONDITION`, carrying
   the message), or the deadline elapses (`DEADLINE_EXCEEDED`). It is the
   deletion counterpart of the existing `waitVolumeReady`.

Blocking is explicitly sanctioned by the CSI spec, which places the timeout with
the CO and asks only that the plugin be idempotent:

> Any of the RPCs defined in this spec MAY timeout and MAY be retried. The CO MAY
> choose the maximum time it is willing to wait for a call [...] Idempotency
> requirements ensure that a retried call with the same fields continues where it
> left off when retried.

`DeleteVolume` is idempotent (`NotFound` → `OK`), and the spec's own recovery
behaviour for `FAILED_PRECONDITION` is "retry with exponential back off" — which
is what external-provisioner does, while keeping the PV.

### Consequences

- **The PV survives a refused delete**, so the volume no longer disappears from
  the user's view while its storage is still allocated.
- **The reason reaches the user.** The spec permits `status.message` to be
  surfaced to end users, and external-provisioner puts it on the PVC.
- Transient refusals (a dependent snapshot not yet `Ready`, a
  declared-but-unprovisioned clone) resolve on the CO's next retry with no
  special handling.
- **`DeleteVolume` now blocks**, bounded by `CreateTimeout`. This is why the
  sidecar's `--timeout` had to be aligned first (#20): with upstream's 10s default
  the sidecar would cancel the wait before the driver could finish it.
- Deliberately keyed on the `DeleteBlocked` reason rather than on
  `phase == Error` alone, so a leftover provisioning error is not misread as a
  refusal to delete.
- Both halves have regression tests, each confirmed to fail when its half is
  disabled.

---

## ADR-0028 — The raw snapshot is located by asking ZFS, not by trusting the address recorded on the `ZfsSnapshot`

**Superseded in part by [ADR-0042](#adr-0042--snapshot-delete-strategy-d-mark-with-destroy--d-promote-clones-off-destroy-the-empty-backing-clone):** `@restore-source` and its handling no longer exist.

**Status:** Accepted (2026-08-06) · **Scope:** `internal/zpool/zfs.go`, `internal/controller/zfssnapshot_controller.go` · **Related:** completes [ADR-0020](#adr-0020--the-zfs-clone-graph-is-the-source-of-truth), [known-pitfalls.md](known-pitfalls.md) #17, [snapshot-lifecycle-redesign.md](snapshot-lifecycle-redesign.md) §12.

### Context

`ZfsSnapshot.Spec.Dataset` + `.SnapshotName` form a recorded address for the raw
ZFS snapshot, `<dataset>@<snapshotName>`, written once when the snapshot is taken.
`reconcileDelete` recomputed that address and destroyed it.

`zfs promote` relocates the origin snapshot — and every snapshot older than it —
onto the promoted clone. The recorded address does not follow. Two behaviours that
are each correct in isolation then combine badly: the address is stale, and
`Destroy` is deliberately `NotExist`-tolerant (D11, so an already-relocated
snapshot is not an error). The result is a silent no-op followed by finalizer
release — the `ZfsSnapshot` disappears while the real snapshot survives on
whatever dataset now holds it, referenced by nothing.

Measured on the pool-verified fake: with `csi-snap-a` (older) and `csi-snap-b` on
one volume and a PVC restored from `snap-b`, deleting `snap-b` promotes the
restored PVC and drags the untouched `csi-snap-a` onto it. Deleting `snap-a` then
left `tank/k8s/pvc-restored@csi-snap-a` orphaned.

Severity was bounded — no data loss, restores unaffected (they resolve through the
backing clone, which a promote re-parents rather than invalidates), nothing
blocked, and the orphan reclaimed once the dataset carrying it was destroyed — but
it is retained space and a confusing `zfs list` in the meantime.

This is [ADR-0020](design-decisions.md)'s anti-pattern surviving in the one place
that review did not reach. ADR-0020 stopped mirroring the clone *graph*; this was
the snapshot's *address*.

### Options weighed

- **Hold the finalizer** while a snapshot with that short name exists anywhere on
  the pool. Rejected: re-introduces a "wait for something to disappear" loop and
  never says *who* is supposed to destroy it.
- **Accept and document** the reclaim behaviour in a runbook. Defensible on the
  measured severity, but leaves a mirror in place and asks operators to recognise
  expected garbage.
- **Ask ZFS where the snapshot is.** Accepted — the only option that removes the
  mirror rather than compensating for it.

### Decision

Add `ZFS.FindSnapshot(ctx, pool, suffix)`, a pool-wide
`zfs list -H -o name -t snapshot -r <pool>` matched on the part after `@`, and use
its result in `reconcileDelete` in preference to the recorded address. When it
finds nothing, the recorded address is kept and the destroy correctly no-ops,
because "not found" then genuinely means gone.

**The answer is unambiguous**, which is what makes "destroy it wherever it is"
safe rather than merely convenient: driver snapshot short names are
`csi-snap-<uuid>` ([independent-resource-naming-redesign.md](independent-resource-naming-redesign.md)),
`ensureSnapshot` reuses the persisted name on retry, and a promote *moves* a
snapshot rather than copying it — so at most one match can ever exist. The fake
fails loudly if it ever sees more than one, so a modelling error cannot hide here.

Matching keys on the part after `@` only. That is load-bearing: a backing clone is
itself named `csi-snap-<uuid>`, so its self-snapshot renders as
`.../csi-snap-<uuid>@restore-source`; a substring match would find the wrong
object. Covered by a dedicated test.

### Consequences

- The lookup runs once per snapshot deletion, after the backing-clone wait, so it
  is not paid on every requeue.
- **Accepted cost:** the listing is pool-wide, so it scales with the pool's total
  snapshot count. Recorded optimisation, deliberately not taken: a relocated
  snapshot can only land on a dataset in its own clone lineage and cross-prefix
  restores are rejected when `rejectCrossPrefixClones` is set (D6, ADR-0043; no longer guaranteed), so `-r <pool>/<prefix>` would be provably
  sufficient. Pool-wide was chosen because it is unconditionally correct and does
  not depend on that invariant holding; the narrowing is a one-line change if
  profiling ever justifies it.
- `Spec.Dataset` remains what it always was — a record of where the snapshot was
  taken, and the fallback when nothing is found. It is no longer trusted as the
  *current* location.
- Regression test `TestZfsSnapshotReconcile_DestroysRelocatedRawSnapshot` replays
  the measured scenario and was confirmed to fail without the fix.

---

## ADR-0027 — `integrated` snapshot mode is removed; every snapshot is backed by its own clone

**Status:** Accepted (2026-08-06) · **Scope:** `api/v1alpha1/zfssnapshot_types.go`, `internal/csi/{snapshot,clone,controller}.go`, `internal/controller/{promote,zfssnapshot_controller}.go`, `cmd/csi-controller/main.go`, chart · **Related:** [snapshot-lifecycle-redesign.md](snapshot-lifecycle-redesign.md) §11, [lifecycle-protection-matrix.md](lifecycle-protection-matrix.md) §6.1, supersedes D8.

### Context

Two snapshot mechanisms existed for historical reasons. `integrated` (a plain
`zfs snapshot` on the live dataset) came first. `standalone` (raw snapshot plus
an owned backing-clone `ZfsDataset`) was added because it complies with the CSI
spec and is more usable. `integrated` was kept under an explicit condition: only
for as long as it caused no problems. D8 made the mode selectable per
`VolumeSnapshotClass`.

Investigation on 2026-08-06, partly by executing scenarios against the
pool-verified ZFS fake rather than reasoning about them, established that the
condition no longer holds:

1. **It is the sole reason a volume delete can be refused.** The second clause of
   `checkSnapshotDependents` fires only for `integrated`. CSI v1.11.0 requires a
   plugin that cannot delete a volume without affecting its snapshots to return
   `FAILED_PRECONDITION`; `standalone` puts the driver in the compliant branch,
   `integrated` was the only thing keeping it out.
2. **Its restores do not survive `zfs promote`.** An `integrated` restore clones
   the raw snapshot on the live source volume. A promote relocates that snapshot
   — along with every snapshot older than it — onto the promoted clone, after
   which the recorded path no longer holds it and the restore fails. A
   `standalone` restore clones `<backing>@restore-source`; a promote re-parents
   that backing clone rather than invalidating it.
3. **Mixing modes on one volume was constructible and unreported.** Nothing bound
   a volume to a single mode, so one PVC could carry snapshots with different
   deletion and restore semantics, and `DeleteVolume` reports none of it.
4. **Empty `Mode` meant `integrated`,** so legacy objects defaulted to the
   fragile mechanism.

Executed evidence for the promote interaction: with an older `integrated`
snapshot and a newer `standalone` one on the same volume, deleting the volume is
refused while the integrated snapshot is live, and — if it is merely terminating
— proceeds and pulls `csi-snap-i` onto the standalone backing clone while its
`ZfsSnapshot` still records the original dataset.

### Options weighed

- **Keep both, document the hazards.** Rejected: the hazards are silent, and the
  mixing case has no guard that could be added cheaply — a volume would need to
  be pinned to one mode, which is a new constraint invented to protect a legacy
  mechanism.
- **Keep `integrated`, forbid mixing.** Rejected for the same reason, and it
  leaves the CSI non-compliance and the promote fragility untouched.
- **Remove `integrated`.** Accepted.

### Decision

Remove the mode concept entirely. `ZfsSnapshotMode`, its two constants, and
`ZfsSnapshotSpec.Mode` are deleted; so are the `--default-snapshot-mode` flag and
the chart's `csiController.snapshotter.defaultMode`. Every snapshot now takes the
former `standalone` path.

A `VolumeSnapshotClass` still carrying `mode: integrated` (or any unrecognised
value) is **rejected** with `InvalidArgument` rather than silently given the
surviving behaviour — changing a class's meaning without telling anyone is
precisely the failure this ADR is about. `mode: standalone` is accepted as a
no-op so classes that named the surviving behaviour keep working.

### Consequences

- `checkSnapshotDependents` keeps only its "snapshot not yet Ready" clause. There
  is no longer any case in which a volume delete must be refused permanently,
  which closes §6.1 of the protection matrix and removes the only trigger for the
  `DeleteVolume` spec deviation recorded in §10.10.
- Restores are unconditionally promote-safe.
- Six mode branches, one API enum, one CEL immutability rule, one flag and one
  chart value are gone; the delete-path test matrix halves.
- **Migration: none required, verified.** `kubectl get zfssnapshots -A` on the
  target cluster returns `No resources found`, and `volumesnapshotclasses` is not
  a known resource type there at all — so no `ZfsSnapshot` exists and none could
  have been created through the CSI path. This confirms rather than assumes D8's
  reasoning. Any pre-existing object would in any case simply lose `spec.mode` to
  CRD pruning and be reconciled as before.
- **Accepted cost:** one `csi-snap-*` sibling dataset per live snapshot, which is
  more `zfs list` noise and more surface inside a `zfs send -R` subtree than
  `integrated` produced. §2.5's flat-sibling placement keeps `send -R` correct and
  a clone consumes no space until it diverges, so this is presentation rather than
  cost — but it is a real difference for an admin reading the pool.
- Does **not** address §12 (a promote can relocate a snapshot while its
  `ZfsSnapshot` keeps the old address), which affects the surviving path too and
  needs its own decision.

---

## ADR-0026 — A `ZfsDataset` spec is a standing declaration: a dataset that disappears is recreated

**Status:** Superseded by ADR-0037 (was: Accepted 2026-08-05) · **Scope:** `internal/controller/zfsdataset_controller.go` — **no code change**; this records existing behaviour as intentional · **Related:** [runbooks.md](runbooks.md), [known-pitfalls.md](known-pitfalls.md) #18.

### Context

The reconciler provisions with "only create when the object is absent", which
cannot distinguish *never provisioned* from *provisioned once, gone now*. A
review raised the second case as a data-loss hazard: a dataset that vanishes is
silently recreated empty, the export comes up, the workload starts on empty
storage, and nothing anywhere reports that data was lost.

The guard proposed was to refuse creation when `status.phase` was already
`Ready`, reporting a `DatasetVanished` error instead.

### Decision

**Recreate.** `ZfsDataset.spec` declares that a dataset must exist at
`spec.dataset`; when it does not, the reconciler makes it exist. That is the
plain level-triggered reading of a spec, and it is also what makes **resetting a
volume by destroying its dataset** a supported operation — destroy it on the
host, and the agent rebuilds it empty from the spec.

Why this beats the guard:

- `status.phase == Ready` is a poor proxy for "data existed": it is equally true
  in the seconds after a deliberate reset.
- The guard would turn a one-command reset into CR surgery (clear the status, or
  delete and recreate the object), for a signal that is unreliable anyway.
- The recreate path is already built for it. `applyRootOwnership` runs in the
  create-absent branch, so uid/gid/mode are reapplied; `create` applies the
  spec's properties; and for zvols `FormatAndMount` finds no filesystem on the
  fresh device and formats it with the fsType the PV requested (`Status.FSType`
  is not consulted for that branch), so a reset zvol returns usable rather than
  tripping the mismatch check.

### Alternatives considered

- **Refuse to recreate once `status.phase` was `Ready`.** Rejected as above: it
  removes a supported capability to guard against a case it cannot reliably
  detect.
- **Recreate, but mark the object Degraded.** Rejected: every deliberate reset
  would then leave the volume permanently looking broken.

### Consequences

- Destroying a dataset on the host is a supported reset; the driver restores it
  with the declared properties and ownership.
- Recreation is **silent**. An unintended disappearance is indistinguishable
  from a deliberate reset, so detecting one is the operator's job (pool health,
  backups) — not something the driver claims to do.
- During a rename, a reconcile landing between the `zfs rename` and the
  `spec.dataset` edit recreates an empty dataset at the *old* path. That orphan
  is a consequence of this decision rather than a defect; keeping the two steps
  adjacent, and cleaning up afterwards, is covered in [runbooks.md](runbooks.md).
- No code changes. This entry exists so the behaviour is not re-raised as a bug
  — it was, once, precisely because nothing recorded it as deliberate.

---

## ADR-0025 — A `ZfsSnapshot` resolves its source dataset path through `SourceVolume`, treating `Spec.Dataset` as a fallback record

**Status:** Accepted (2026-08-04) · **Scope:** `internal/controller/zfssnapshot_controller.go` (new `sourceDatasetPath`), `internal/csi/clone.go` (new `snapshotDatasetPath`), `api/v1alpha1/zfssnapshot_types.go` (field doc) · **Related:** ADR-0021/ADR-0022, [known-pitfalls.md](known-pitfalls.md) #18, [runbooks.md](runbooks.md).

### Context

`CreateSnapshot` copies the source's `Spec.Dataset` onto the new `ZfsSnapshot`,
and every consumer then rebuilt the full ZFS name from that copy —
`<poolName>/<Spec.Dataset>@<Spec.SnapshotName>` — in the create path, the delete
path, the backing clone's sibling path and its `Source.Snapshot`, plus the
integrated-mode restore in the CSI controller.

Location fields are deliberately mutable (api-conventions §5) precisely so a
`zfs rename` can be followed by repointing `ZfsDataset.Spec.Dataset`. A ZFS
snapshot moves with its dataset, so after such a rename the snapshot is still
perfectly intact at the new path — but the copy recorded on the `ZfsSnapshot`
still names the old one. Every existing snapshot of a renamed dataset therefore
pointed at a path that no longer exists: creates and deletes would target
nothing, and an integrated-mode restore would clone from a stale name. The only
repair was to hand-edit every affected `ZfsSnapshot`.

This is ADR-0021's finding one layer down. The CR already carries the right
reference — `Spec.SourceVolume`, the source `ZfsDataset`'s object name, which is
stable by construction (independent-resource-naming-redesign.md) — and it was
being used only for back-references and `ListSnapshots` reporting, while the
derived, drift-prone copy drove the actual ZFS commands.

### Decision

Both consumers resolve the path through `SourceVolume` when it is set and the
object still exists, and fall back to `Spec.Dataset` otherwise. The fallback is
not a hedge: a standalone snapshot is *designed* to outlive its source (D15), and
once the source is gone the recorded copy is both the only answer available and
the correct one — by then the raw snapshot has been relocated onto the backing
clone anyway, and the delete path's `Destroy` is `NotExist`-tolerant.

`Spec.Dataset` is not rewritten to match. Keeping it as a historical record
avoids re-creating the mirror problem of pitfall #17; the field doc now says so
explicitly.

### Consequences

- Renaming a dataset no longer strands its snapshots; nothing has to be
  hand-edited alongside it. The supported procedure is in
  [runbooks.md](runbooks.md).
- One extra `Get` per snapshot reconcile and per snapshot-sourced `CreateVolume`.
  In the reconciler it uses the cached client on the create path and the
  uncached `gateReader()` on the delete path (ADR-0023).
- `reconcileStandaloneCreate` takes the resolved path as a parameter rather than
  reading `snap.Spec.Dataset` itself, so there is a single resolution point per
  reconcile.
- Pre-existing snapshots with no `SourceVolume` keep working through the
  fallback, unchanged.
- Regression test: `TestZfsSnapshotReconcile_FollowsRenamedSourceDataset` gives a
  snapshot a deliberately stale `Spec.Dataset` and asserts the ZFS command lands
  on the source's current path.

---

## ADR-0024 — Readiness gates evaluate the object the write returned, never a re-read

**Status:** Accepted (2026-08-04) · **Scope:** `internal/controller/zfsshare_controller.go` (`Reconcile`), `internal/controller/zfsshareattachrequest_controller.go` (`reconcileVolume`) · **Related:** [known-pitfalls.md](known-pitfalls.md) #19.

### Context

Both aggregation reconcilers write a child object with `controllerutil.CreateOrUpdate`
and then decide whether the child is *live for its current spec*, by comparing
`Status.ObservedGeneration >= Generation`. Both did that comparison on a **fresh
`Get`** issued immediately after the write — through the manager's cache.

That is a read-your-own-write, and it inverts the gate. An informer that has not
yet received the update event returns the pre-update copy, whose *old*
`ObservedGeneration` matches its *old* `Generation`. The gate therefore passes at
exactly the moment it should fail: right after the spec changed. Concretely, an
allow-list change (a second node attaching, or a node detaching) could mark the
`ZfsShare` `Bound` and the attach request `Ready` while the node-local aggregator
had not yet applied the new authorization — so `ControllerPublishVolume` returns
and kubelet mounts against an export that does not yet permit it. Rejecting that
precise situation is the stated purpose of the generation gate (ADR-0010).

### Decision

Drop the re-`Get`. `CreateOrUpdate` writes the API server's response back into the
object it was handed, so after it returns that object carries the authoritative
`Generation` *and* the server's current `Status`. Both reconcilers now evaluate
the gate on it directly, and the attach-request reconciler returns that same
object to its caller instead of a re-read one.

### Consequences

- The gate can no longer pass on stale data. When the object was just updated the
  new `Generation` outruns `ObservedGeneration`, so the share reports `Exporting`
  and requeues until the node confirms — the intended behaviour.
- When `CreateOrUpdate` is a no-op the object is the copy its internal `Get`
  produced, which may be *behind* on status. That only ever delays readiness by
  one watch event, never advances it: the failure direction is safe.
- One fewer API/cache read per reconcile in both controllers.
- Not unit-testable with the controller-runtime fake client, which has no cache
  and therefore cannot be stale against itself. The invariant is carried by the
  code comments at both sites; the cache-lag cases that *are* reproducible (by
  handing a reconciler divergent cached/API readers) are covered under ADR-0023.

---

## ADR-0023 — Decisions that destroy or move something read through the API server, not the informer cache

**Status:** Accepted (2026-08-04) · **Scope:** `internal/controller/zfsdataset_controller.go`, `internal/controller/zfssnapshot_controller.go`, `internal/controller/promote.go`, `internal/controller/zfsshareattachrequest_controller.go` (new `gateReader()` on each reconciler), `cmd/operator/main.go` · **Related:** [known-pitfalls.md](known-pitfalls.md) #19 and #4.

### Context

The agent and the operator read through `mgr.GetClient()`, i.e. the manager's
informer cache — eventually consistent by construction. That is the right default
for level-triggered reconciliation, where being a watch event behind only delays
convergence. It is the wrong default for the handful of reads whose answer
authorises an **irreversible** act:

- `beforeDestroy`'s gates (`checkSnapshotDependents`, `checkOwningSnapshotLive`,
  `checkPendingCloneDependents`, plus `assertDriverSnapshot`) decide whether a
  `zfs destroy` may proceed;
- `ZfsSnapshotReconciler.reconcileDelete` decides whether the backing clone is
  gone before tearing down the raw origin snapshot;
- `reconcileVolume` deletes the `ZfsShare` — unexporting a volume a node may be
  mounted on — when it sees no attach requests, and picks the single node a zvol
  is exported to.

Every one of these fails **open** on a stale read: an object the cache has not
received yet reads as "absent", i.e. "nothing to protect". Two properties make
that likely rather than theoretical. The objects are authored by a *different
process* — the CSI controller, which uses an uncached `client.New` and so writes
land at the API server instantly — and most of the gates read a *different kind*
than the one that triggered the reconcile (a `ZfsDataset` reconcile listing
`ZfsSnapshot`s), so the two informers have no ordering relationship whatsoever.
The window is a normal delete-then-recreate flow, not an exotic race.

That `checkPendingCloneDependents` exists at all is itself an acknowledgement of
this ordering problem (D21: "the object is created by the CSI controller before
the agent runs `zfs clone`") — it was just being enforced against a data source
that cannot see the object it is looking for.

### Decision

Each affected reconciler gains an `APIReader client.Reader` field, wired
automatically in `SetupWithManager` from `mgr.GetAPIReader()` (so production
cannot forget it) and exposed through a `gateReader()` accessor. Only the reads
listed above use it; everything else keeps the cache. The operator additionally
now **fails fast when `POD_NAMESPACE` is unset**, because the namespaced cache
scoping that keeps its Secret informers legal is conditional on that variable
(pitfall #4).

The rule this generalises to: *the cache answers "what is the world like?"; the
API server answers "may I destroy this?"*.

### Alternatives considered

- **Make every read authoritative.** Rejected: it discards the informer's entire
  purpose and turns steady-state reconciliation into API-server load, to fix a
  problem that only exists on a handful of branches.
- **Give the gates a fail-closed polarity instead** (treat "absent" as
  "blocked"). Rejected: it would block every legitimate delete, since "absent" is
  also the normal answer. Note `assertKnownDatasets` already has this polarity
  naturally — an unknown clone refuses the promote — which is why it was never
  exposed.

### Consequences

- A live LIST/GET on the delete path (rare) and on the share-teardown and
  zvol-winner paths; steady-state reconciliation is untouched.
- The window narrows to a genuine race: a live read still cannot see an object
  created a microsecond later. Ordering of the actual create/delete sequence
  remains the responsibility of finalizers and the pending-dependent gate; this
  removes the *systematic* multi-second lag on top of it.
- Reproducible in tests by handing a reconciler a cached client and an
  `APIReader` backed by different fake objects — the shape used by
  `TestZfsDatasetReconcile_DeleteGateReadsThroughAPIReader` and
  `TestAttachRequest_StaleCacheDoesNotTearDownLiveShare`.
- `detachAndCleanSnapshots`, `detachSnapshotClones`, `assertKnownDatasets` and
  `assertDriverSnapshot` now take a `client.Reader` rather than a
  `client.Client`, which also documents at the type level that they only read.

---

## ADR-0022 — The CSI `volume_context` carries no routing information at all

**Status:** Accepted (2026-08-04) · **Scope:** `internal/csi/controller.go` (`CreateVolume`; the `CtxPoolGUID`/`CtxDataset`/`CtxProtocol` constants are deleted), `internal/csi/node.go` (`NodePublishVolume`) · **Refines:** ADR-0021, which kept the cached `volume_context` fields as a fallback and kept `CreateVolume` populating them. That fallback and that population are both removed here; ADR-0021 is otherwise unchanged and still records why the live `ZfsDataset` lookup is the right resolution mechanism.

### Context

ADR-0021 made `NodePublishVolume` resolve poolGUID, dataset and protocol live from
the `ZfsDataset` CR, but left the cached `volume_context` values in place as a
fallback, and left `CreateVolume` populating them so that fallback stayed
meaningful. Reviewing that immediately afterwards, the fallback turns out to be
unjustified on every axis:

- **It cannot help in the case that motivates it.** A publish also needs
  `resolvePool`, an equally live, equally *uncached* `Get`
  ([cmd/csi-node/main.go](../cmd/csi-node/main.go) builds the node client with
  `client.New`, deliberately — pitfall #4) with no fallback of its own. If the
  API server is unreachable the publish fails regardless, so the fallback never
  buys availability.
- **The one case it does cover should fail.** `ZfsDataset` missing while a PV is
  still being mounted means mounting a dataset nothing reconciles any more.
  Failing loudly is the correct answer.
- **It silently re-creates the bug it was added to fix.** A transient API error
  would mount the stale pre-rename path with no signal at all — pitfall #18,
  reintroduced through the back door.
- **There is no compatibility to preserve.** The project is pre-1.0 with no
  installed base; "keeps already-provisioned PVs working during a rollout" buys
  nothing, and every PV that exists has its `ZfsDataset` anyway.

With the fallback gone, populating `volume_context` at `CreateVolume` has no
consumer left. Keeping it would persist an immutable, never-read mirror of
mutable ZFS state into every PV — exactly the trap catalogued as pitfalls #17
and #18, left lying around for the next reader to trust.

### Decision

`NodePublishVolume` resolves poolGUID, dataset path and protocol **exclusively**
from the `ZfsDataset` named by `VolumeId`; any failure of that lookup fails the
publish (`NotFound` when the CR is gone, `Internal` otherwise). `CreateVolume`
returns **no** `volume_context`, and the `Ctx*` key constants are deleted. The
volume id is the only thing the controller hands the node; every other fact is
re-derived live, on every call, from the objects that own it.

### Alternatives considered

- **Keep the fallback but log loudly when it fires.** Rejected: it only adds a
  code path that can fire in situations where failing is the right behaviour.
- **Keep populating `volume_context` for observability** (`kubectl describe pv`
  showing the dataset). Rejected: a stale copy that *looks* authoritative is
  worse than no copy, and `kubectl get zfsdataset <volume-id>` is the live
  answer, one command away.

### Consequences

- A publish for a volume whose `ZfsDataset` was deleted now fails `NotFound`
  instead of quietly mounting a path no controller is maintaining.
- The node plugin's publish path has exactly two live reads (`ZfsDataset`,
  `ZfsPool`), both mandatory, neither cached — a simpler, more honest contract
  than "two live reads plus one snapshot that may disagree with them".
- Test fallout worth noting: most `node_test.go` publish tests never seeded a
  `ZfsDataset` and were therefore exercising the *fallback*, not the ADR-0021
  path. They now seed one via the new `dataset(...)` helper, so they cover what
  production actually does. `TestNodePublish_MissingContext` is replaced by
  `TestNodePublish_UnknownVolumeRejected`.
- PVs created before this change keep their now-ignored `volumeAttributes`; no
  migration is needed (`volume_context` is optional in the CSI spec, and an
  empty `spec.csi.volumeAttributes` is fine for Kubernetes).

---

## ADR-0021 — `NodePublishVolume` resolves poolGUID/dataset/protocol live from `ZfsDataset`, not from cached CSI `volume_context`

**Status:** Accepted (2026-08) · **Scope:** `internal/csi/node.go` (`NodePublishVolume`, new `resolveVolume` helper) · **Full record and incident writeup:** [known-pitfalls.md](known-pitfalls.md) §18.

### Context

`CreateVolume` returns a `volume_context` map (dataset path, pool GUID, protocol),
which `external-provisioner` copies once into `PersistentVolume.spec.csi.volumeAttributes`
— a field that is immutable thereafter by Kubernetes/CSI protocol, not something this
driver controls. `NodePublishVolume` read the dataset path straight out of that cached
copy. This broke down in a real incident: an operator renamed a dataset with `zfs
rename` and updated `ZfsDataset.Spec.Dataset` to match (exactly the workflow
independent-resource-naming-redesign.md was meant to make safe, since `ObjectMeta.Name`
— the stable `VolumeId` — never changes), but every subsequent mount still used the
stale pre-rename path baked into the PV, because nothing ever re-reads
`volume_context` after volume creation.

This is the same bug class as ADR-0020/pitfall #17 (a mirrored/cached copy of external
state being trusted as authoritative), just at the CSI protocol boundary: the one
genuinely authoritative source for "what dataset backs this volume right now" is the
`ZfsDataset` CR, keyed by the immutable `VolumeId`, not the one-time `volume_context`
snapshot frozen into an unmodifiable Kubernetes object.

The same reasoning extends to `poolGUID` and `protocol`: `protocol` is a pure
function of `Spec.Type` (`ParseParams` enforces the 1:1 mapping
filesystem↔nfs, volume↔nvmeof at `CreateVolume` time — see
[internal/csi/params.go](../internal/csi/params.go)), and `poolGUID` is stored
verbatim on the CR. There was never anything protocol-specific that
`volume_context` carried that isn't already, and more durably, on the
`ZfsDataset` CR reachable via the one reference CSI already guarantees is
stable (`VolumeId`).

### Decision

`NodePublishVolume` now calls `resolveVolume(ctx, volumeID)`, which does a live `Get`
of the `ZfsDataset` CR named `volumeID` and returns its `Spec.PoolGUID`, `Spec.Dataset`,
and a `protocol` derived from `Spec.Type`. The cached `volume_context` fields are used
**only** as a fallback if that lookup errors *and* the request's `volume_context` is
itself complete (e.g. the CR is genuinely missing but this is an old/already-published
PV) — otherwise the caller gets an `InvalidArgument` naming both failures. No PV field is
touched; existing PVs need no migration. csi-node's RBAC already grants `get` on
`zfsdatasets` (added alongside ADR-0019's D10 FSType tracking), so no chart change was
required. `CreateVolume` keeps populating `volume_context` as before, purely to keep that
fallback path meaningful.

### Consequences

- A dataset rename (`zfs rename` + `Spec.Dataset` edit) now takes effect on the very next
  mount/remount, with no PV delete/recreate needed — closing the gap the incident
  exposed. The same is true of any future change to how poolGUID/protocol are
  represented, since neither is trusted from the cached copy either.
- `NodePublishVolume` now issues one extra `Get` per publish call (replacing what was
  previously zero); negligible against a cached controller-runtime client (pitfall #4
  already requires the node's client to be configured this way).
- Scope check: no other `internal/csi/*.go` call site reads `vctx[CtxDataset]`,
  `vctx[CtxPoolGUID]`, or `vctx[CtxProtocol]`; `NodeExpandVolume` already resolved
  NQN/pool live and needed no change. This driver has no `NodeStageVolume`/
  `NodeUnstageVolume` to audit.

---

## ADR-0020 — The live ZFS clone graph is the source of truth for delete-path dependents

**Superseded in part by [ADR-0042](#adr-0042--snapshot-delete-strategy-d-mark-with-destroy--d-promote-clones-off-destroy-the-empty-backing-clone):** `@restore-source` and its handling no longer exist.

**Status:** Accepted (2026-08-03) · **Scope:** `internal/zpool` (`ZFS.ListSnapshots`, `ZFS.Clones`), `internal/controller` (`promote.go` rewritten, `zfsdataset_controller.go`, `zfssnapshot_controller.go`), `internal/csi` (`clone.go`, `snapshot.go`) · **Supersedes:** the `promoted-onto.<name>`/`restored-by.<name>` finalizer mechanism described in ADR-0019's Decision section (that ADR is otherwise unchanged and still describes the modes, the backing clone, and `zfs promote` as the core primitive) · **Full record:** [snapshot-lifecycle-redesign.md](snapshot-lifecycle-redesign.md) D17–D26 and §9.

### Context

ADR-0019 recorded the ZFS clone graph in Kubernetes — a `promoted-onto.<name>` or
`restored-by.<name>` finalizer per dataset-to-dataset dependency — and replayed it at
delete time to decide what to promote. A code review of `ef6a39b..9db3041` found four
critical defects that all reduce to that mirror drifting from reality (full reproductions
in the linked doc §9.1): a direct PVC-to-PVC clone became permanently undeletable once its
source was deleted; `DeleteSnapshot` with a live restored PVC hung in `Terminating`
forever; two restores from one snapshot produced tracking that named the wrong object; and
chained backing clones — a state this project's own live-pool run had already recorded —
were not tracked at all.

The mirror cannot be made reliable by making it more thorough. A single `zfs promote`
rewrites **four** edges at once: it relocates the origin snapshot *and every snapshot
older than it* onto the promoted clone, re-parents every sibling clone of those snapshots,
gives the promoted clone the former parent's previous origin, and turns the former parent
into a clone of it. The implementation recorded one of the four. Recording all four would
still leave the mirror one interrupted reconcile away from being wrong, because nothing
makes "perform the ZFS operation" and "update the mirror" atomic.

The defects were invisible to CI because the `fakeZFS` double had no snapshot table, a
`Destroy` that never refused, and a `Promote` that always cleared `origin` — the last of
which the project's own 2026-07-31 errata had already shown to be false.

### Decision

**Ask ZFS at the moment of deletion; delete the tracking finalizers entirely.** They are
removed, not demoted to advisory, so exactly one finalizer concept remains repo-wide:
"run the external side-effect before the object is allowed to disappear".

`beforeDestroy` now enumerates a dataset's own snapshots (`zfs list -t snapshot -d 1 -s
creation`) and each snapshot's dependents (the `clones` property — one property read, no
pool-wide enumeration), promotes dependents away in a bounded fixpoint until none remain,
then destroys whatever driver-owned artifacts are left. Nothing is remembered between
reconciles, so nothing can go stale and a crash mid-sequence simply resumes from the truth.

Kubernetes still decides whether deletion may proceed at all, but only by reading
*desired* state — `spec` and object lifecycle, never derived bookkeeping: an in-flight or
integrated-mode dependent snapshot blocks (D3/§3.2), a live owning `ZfsSnapshot` blocks
(closing the one genuine data-loss path found), and a dependent that declares this dataset
as its clone source but has not been provisioned yet blocks (D21) — that last one covering
strictly more of the restore race than the finalizer ever did.

Anything the driver did not create is refused loudly rather than guessed at (D18): a
snapshot is destroyed only if its short name matches a driver-created form, a clone is
promoted only if it maps to a known `ZfsDataset`, and a `csi-snap-<uuid>` that a live
`ZfsSnapshot` still claims is never touched. There is no fallback to `zfs destroy -r`.

**Rejected:** extending the finalizer mirror to cover the remaining three edges (the code
review's own recommendation). It grows the mechanism that produced every one of the four
defects while leaving the atomicity gap untouched, and it would additionally require
re-reading each dependent's origin *after the whole batch* rather than after its own
promote, since a later sibling promote invalidates an earlier reading.

### Consequences

- All four defects are fixed, each with a named regression test (linked doc §9.1). Their
  shared root cause is catalogued as [known-pitfalls.md](known-pitfalls.md) class 17,
  "Mirroring external (ZFS) state in Kubernetes objects".
- Correctness now rests on the test double's fidelity, so that fidelity is itself tested:
  `TestFakeZFSPromote_MatchesLivePoolVerification` replays the 2026-07-31 six-snapshot
  scrambled-order run and reproduces its converged final state verbatim, chained non-empty
  origins included.
- Promoting *one* dependent detaches a snapshot from all of them, because ZFS re-parents
  the siblings in the same operation. Sequences that previously issued N promotes now
  issue one.
- Dependency *provenance* is unaffected and needed no replacement (D20): creation lineage
  already lives immutably in `spec` (`Source.Snapshot`/`Source.Volume`, `SourceVolume`,
  owner references). Only the promote *action trail* was unrecorded, and structured log
  lines cover it. A `status.dependents` mirror and Kubernetes Events were both rejected —
  the former is derivable from `zfs list -o name,origin`, the latter expires in about an
  hour.
- Cost: one `zfs list` plus one property read per snapshot on the delete path, and the
  loss of the `kubectl`-side view of current dependencies.
- A clone or snapshot created outside the driver inside its own `datasetPrefix` now blocks
  that dataset's deletion until a human resolves it. Accepted: the prefix is designated to
  the driver and administrators only intervene there in emergencies.
- Landed in the same pass, recorded separately as D24/D25 in the linked doc:
  `ZfsSnapshot.Spec.Mode` and `Spec.SourceType` became immutable via CEL while every
  *location* field stayed deliberately mutable ([api-conventions.md](api-conventions.md)
  §5), and `CreateSnapshot` now captures the source's `fsType`/`volblocksize`/properties so
  ADR-0019's D10 compatibility checks still apply once the source volume is gone — which,
  for `standalone` snapshots, is the normal case rather than an edge one.
- **Verified against a real pool** (2026-08-03,
  [delete-path-verification-2026-08-03.md](delete-path-verification-2026-08-03.md)). The
  2026-07-31 run executed no `zfs destroy` at all, which is precisely where the four
  defects lived, so the destroy half was re-run separately: all four scenarios against the
  live `spinning-archive` pool in an isolated scratch subtree, 18 checks, 0 failures, and
  zero uses of `zfs destroy -r`. Real ZFS matched the Go test double in every case,
  including where the model contradicted a hand-written expectation.

---

## ADR-0019 — Independent snapshot lifecycle via `zfs promote`; dual standalone/integrated mode

**Status:** Accepted (2026-08-02) · **Scope:** `internal/zpool` (`ZFS.Promote`), `internal/controller` (`zfsdataset_controller.go`, `zfssnapshot_controller.go`, new `promote.go`), `internal/csi` (`clone.go`, `snapshot.go`), `api/v1alpha1` (`ZfsSnapshotSpec.Mode`), chart (`csiController.snapshotter.defaultMode`) · **Full record:** [snapshot-lifecycle-redesign.md](snapshot-lifecycle-redesign.md).

### Context

`ZfsDatasetReconciler`'s `DeleteVolume` path ran `zfs destroy -r`, which silently destroys
all of a volume's own ZFS snapshots when the volume itself is deleted — violating the CSI
requirement that a volume's snapshots survive its deletion. The full investigation (D0-D16
in the linked doc) considered Ceph-style "trash" (rename+defer) and rejected it: a ZFS
dataset with live snapshots has no operation to free only its own private data while
leaving snapshots attached, so trash would leave the entire deleted volume's storage
allocated for as long as any snapshot survives — an unbounded, silent leak on this
project's own long-retained-backup-snapshot use case. `zfs promote` (reversing a clone's
parent/child relationship with its origin snapshot) is the ZFS-native primitive Ceph's RBD
lacks, and reclaims the deleted volume's own data immediately and unconditionally instead.

### Decision

Two selectable `ZfsSnapshotSpec.Mode` values, resolved at `CreateSnapshot` time from a
`VolumeSnapshotClass` `mode` parameter (falling back to `csiController.snapshotter.defaultMode`,
chart default `standalone`; unset/legacy snapshots are treated as `integrated`):

- **`standalone`** (new default): `CreateSnapshot` takes the raw snapshot, then provisions
  an owned, child `ZfsDataset` "backing clone" from it (flat sibling under the source's own
  prefix, named after the already-independent `Spec.SnapshotName` — no new naming scheme
  needed thanks to ADR-0018), and takes a fixed `@restore-source` self-snapshot on it.
  Restores always clone from `<backing-clone>@restore-source`, never the raw snapshot.
  `DeleteVolume` promotes every `Ready` standalone dependent's backing clone away
  (unconditionally) instead of blocking, then destroys the source with a **non-recursive**
  `zfs destroy` (safe now that every tracked dependent has been promoted off it first).
  `DeleteSnapshot` deletes the backing-clone `ZfsDataset` object and waits for
  `ZfsDatasetReconciler`'s own promote-then-destroy delete path to finish it, then performs
  the required (not best-effort) raw-origin-snapshot cleanup on the true source.
- **`integrated`** (today's original behavior): plain `zfs snapshot`, no backing clone.
  `DeleteVolume` blocks (requeues) while any live `integrated`-mode dependent exists —
  there's nothing to promote in this mode.

Direct PVC-to-PVC clones (ADR-0009, no `VolumeSnapshot` involved) are always promoted away
unconditionally on `DeleteVolume`, no mode toggle. A generalized `promoted-onto.<name>`/
`restored-by.<name>` finalizer mechanism tracks any dataset-to-dataset dependency the
promote machinery creates (e.g. two simultaneous restores from one snapshot — promoting
one reparents the other onto it instead of freeing it, per real, documented ZFS behavior),
so every object stays independently deletable in any order. Cross-`datasetPrefix` restores
were originally rejected outright (`InvalidArgument`) to keep a backing clone's origin inside
the same replicated subtree for `zfs send -R` compatibility; that is now opt-in via
`rejectCrossPrefixClones` (ADR-0043).

### Consequences

- Snapshots now genuinely survive their source volume's deletion in `standalone` mode
  (the actual bug motivating this work), with no CO-visible blocking.
- **D10 (property/fsType compatibility on clone/restore) and `Status.FSType` tracking were
  initially deferred, then implemented in a follow-up pass (2026-08-03)**: `ZfsDataset.Status.FSType`
  is set once by the node plugin the first time it formats a zvol (`internal/csi/node.go`'s
  `recordFSType`, best-effort). `internal/csi/mount.go`'s `FormatAndMount` skips a redundant
  `mkfs` when the device is already formatted with the *matching* requested type, and **fails
  loudly** (refuses to mount) if the device already carries a *different* type — verified
  against actual upstream practice (`k8s.io/mount-utils`'s `formatAndMountSensitive` and
  ceph-csi's `mountVolumeToStagePath`, both of which still attempt the mount with the
  requested type and let it fail rather than silently substituting the on-disk one); an
  earlier version of this fix incorrectly auto-substituted the existing type; corrected to
  match both upstream behavior and this project's own ADR-0013 "fail loud on
  misconfiguration" precedent. `resolveContentSource`
  now rejects (`InvalidArgument`) a clone/restore whose resolved `volblocksize`, `property.*`
  overrides, or requested `fsType` diverge from the source's recorded/actual values, for both
  content-source paths and both snapshot modes; absent source data (deleted source, or a
  never-formatted volume) is treated as unconstrained, not as a mismatch.
- Test coverage uses a fake `ZFS` double (including a `Promote` model of ZFS's real
  sibling-clone reparenting); the D16 promote-ordering fixpoint loop's real-pool edge cases
  are not independently re-verified here, relying instead on the linked doc's own
  2026-07-31 live-pool verification.

---

## ADR-0018 — Independent, opaque ZFS-facing names for `ZfsDataset`/`ZfsSnapshot`

**Status:** Accepted (2026-08-02) · **Scope:** `internal/csi` (`CreateVolume`, `CreateSnapshot`, `ensureVolume`, `ensureSnapshot`, `volumeSpecCompatible`), `internal/controller/zfsdataset_controller.go` (`clone()`) · **Full record:** [independent-resource-naming-redesign.md](independent-resource-naming-redesign.md).

### Context

`CreateVolume`/`CreateSnapshot` fed the CO-provided CSI `Name` directly into both
the Kubernetes object identity (`ObjectMeta.Name`) and the literal ZFS-facing
path (`ZfsDataset.Spec.Dataset`, `ZfsSnapshot.Spec.SnapshotName`). Investigation
(detailed in the linked doc) confirmed this was always safe in practice —
`external-provisioner`/`external-snapshotter` only ever pass Kubernetes-generated
UUIDs, never raw user text — but coupling the ZFS path to an upstream sidecar's
internal naming convention (an implementation detail, not a CSI-spec guarantee)
was still worth removing, Ceph-CSI-style, at a fraction of the cost of a full
volume/snapshot journal (which would have required decoupling `ObjectMeta.Name`
itself, touching ~80 call sites).

### Decision

Keep `ObjectMeta.Name` exactly as the CSI-provided `VolumeId`/`SnapshotId`
(zero changes to any of the ~80 existing call sites keyed off it, and idempotency
stays free via etcd name uniqueness). Generate a fresh, independent, opaque leaf
identifier for the two ZFS-facing fields on first creation only, using the
already-vendored `github.com/google/uuid`:
- `ZfsDataset.Spec.Dataset`'s leaf: `csi-vol-` + `uuid.New().String()`.
- `ZfsSnapshot.Spec.SnapshotName`: `csi-snap-` + `uuid.New().String()`.

On an idempotent retry (`ensureVolume`/`ensureSnapshot` finds an existing
object), the candidate is discarded and the already-persisted value is treated
as authoritative — both helpers now return the persisted spec instead of `nil`
so the caller can pick up the real dataset/snapshot-name. `volumeSpecCompatible`
and `ensureSnapshot`'s compatibility check were updated to drop the
`Dataset`/`SnapshotName` equality requirement accordingly (no longer
deterministically recomputable by the caller).

ADR-0009's direct-clone path (`zfsdataset_controller.go`'s `clone()`) had the
same exposure in its intermediate `"@clone-" + vol.Name` snapshot suffix; this
is purely internal/ephemeral (re-derived fresh every reconcile, never
persisted), so it was closed by using the destination object name directly as
the suffix (`cloneSnapshotSuffix`) rather than adding a new persisted field.
(An interim revision hashed the name with SHA-256 truncated to 16 hex chars;
this was reverted back to the raw name once it became clear the API server
already guarantees `ZfsDataset` object names are DNS-1123-safe — and thus
ZFS-safe — making the hash pure overhead. Using the raw name also matches how a
`ZfsSnapshot`'s backing clone is named directly after `Spec.SnapshotName`
rather than a derived hash.)

### Consequences

- `resolveContentSource`, `ListSnapshots`, status reporting, etc. needed no
  changes — they already read `Spec.Dataset`/`Spec.SnapshotName` off the
  fetched object rather than recomputing a path from the CSI id.
- The snapshot-lifecycle redesign's backing-clone naming can now reuse
  `Spec.SnapshotName` directly (already independent/opaque) instead of the raw
  CSI snapshot name.

---

## ADR-0017 — Keep one CSI driver for both protocols; reject cross-protocol/type restores in-controller

**Status:** Accepted (2026-07-29) · **Scope:** `internal/csi` (`resolveContentSource`, `ZfsSnapshotSpec.SourceType`) · **Builds on** the single-driver StorageClass/protocol model (ADR-0002), the `ZfsDataset`/`ZfsSnapshot` CRD taxonomy (ADR-0006, ADR-0008) and the same-pool/same-type clone/restore checks (ADR-0009).

### Context

A single CSI driver name (`simple-zfs-csi.io`) serves both protocols (`nfs` =
filesystem, `nvmeof` = zvol), selected purely by the StorageClass `protocol`
parameter (ADR-0002). This raised the question of whether a snapshot of one
dataset type could be restored into a volume of the other type — e.g. a
filesystem PVC's snapshot restored via an `nvmeof` StorageClass — and whether
that class of mismatch is actually guarded against, given Kubernetes itself
provides no help here (unlike, say, ceph-csi, where `rbd.csi.ceph.com` and
`cephfs.csi.ceph.com` are separate driver names, so `external-provisioner`
refuses to route a cross-backend restore before it ever reaches the driver).

Investigation confirmed the mismatch is already rejected in
`resolveContentSource` (ADR-0009): it compares the source's dataset type
against the target StorageClass's protocol-derived type and returns
`InvalidArgument` on a mismatch. The one gap found was that the source type was
previously derived only via a live lookup of the source `ZfsDataset`, which
returns "unknown" (skipping the check) once that source object is deleted —
e.g. the original PVC was removed but its snapshot retained. This was closed by
recording `SourceType` on `ZfsSnapshotSpec` itself, captured immutably at
`CreateSnapshot` time, mirroring the precedent set by Kubernetes'
`VolumeSnapshotContent.spec.sourceVolumeMode` (also immutable, also captured at
snapshot creation for the same reason).

This left the broader question: given ceph-csi's precedent of splitting by
backend, would splitting this driver into two (e.g.
`nfs.simple-zfs-csi.io` / `nvmeof.simple-zfs-csi.io`) be the better design here
too?

### Decision

**Keep the single CSI driver name for both protocols.** The in-controller
type/protocol check (now hardened against source deletion) is sufficient, and
the one-driver model already matches how CSI drivers conventionally serve
multiple volume modes from a single driver (e.g. `Filesystem` vs `Block`
`VolumeCapability.AccessType`, as EBS/GCE PD/ceph-csi's own RBD driver do) —
the `protocol` StorageClass parameter plays that same role here.

### Alternatives considered

- **Split into two CSI driver names, one per protocol.** Would make the
  mismatch structurally impossible at the Kubernetes plumbing layer (wrong
  driver name never routes to the controller at all), matching ceph-csi's
  `rbd.csi.ceph.com`/`cephfs.csi.ceph.com` split. Rejected: ceph-csi splits by
  *backend* (RBD vs CephFS are different storage systems with independent
  provisioning APIs and sidecar/scaling needs); this project's `nfs` vs
  `nvmeof` split is already made at that layer — `nfs-controller` and
  `nvmeof-controller` are separate binaries/Dockerfiles/DaemonSets. Only the
  CSI *control plane* (provisioning/attach/snapshot bookkeeping against the
  same ZFS pools) is shared, which is the normal scope for one driver name.
  Splitting would double the `CSIDriver` object, the controller Deployment and
  all four of its sidecars (provisioner/resizer/attacher/snapshotter), the node
  plugin's kubelet registration, and the RBAC surface — a large, ongoing
  maintenance cost to trade an already-tested ~15-line in-controller check for
  a Kubernetes-level one.
- **Do nothing (rely only on the live `ZfsDataset` lookup).** Rejected: leaves
  the type check silently skipped once the source dataset is deleted, the
  scenario this ADR set out to close.

### Consequences

- No chart/API-visible change beyond `ZfsSnapshotSpec.SourceType`
  (`internal/csi/snapshot.go`, `internal/csi/clone.go`); existing clusters'
  pre-upgrade `ZfsSnapshot` objects have `SourceType: ""` and transparently fall
  back to the old live-lookup behavior (no migration needed, but they remain
  exposed to the source-deleted edge case until recreated).
- The in-controller checks remain the single enforcement point for
  cross-protocol/type restores; the driver-name split is not planned unless
  NFS and NVMe-oF need independent scaling, RBAC, or upgrade lifecycles in the
  future, at which point this ADR should be superseded.

---

## ADR-0016 — Default `hostExec.mode` to `nsenter`; `chroot` cannot create host mounts on Talos

**Status:** Accepted (2026-07-24); **the `chroot` mode it kept selectable was removed in [ADR-0045](#adr-0045--remove-the-chroot-host-exec-mode-keep-nsenter-and-the-mode-switch)** · **Scope:** Helm `values.yaml` defaults for `discovery.hostExec.mode`, `csiNode.hostExec.mode` and `toolbox.hostExec.mode` (`chroot` → `nsenter`), and the operational guidance in [known-pitfalls.md](known-pitfalls.md) class 15 · **Builds on** the `Runner` host-exec indirection (ADR-0003) and the host-exec observability/mode work (ADR-0013).

### Context

Host-exec runs the host's `zpool`/`zfs`/`mount`/`mkfs` from inside a pod, in one of
two modes:

- **`chroot`** bind-mounts the host root at `/host` and runs `chroot /host <tool>`.
  This changes *path resolution* but **not the mount namespace** — the process stays
  in the pod's namespace.
- **`nsenter`** enters the target PID's (PID 1) **mount namespace** via `hostPID` +
  `/proc/1/ns/mnt`, so the tool runs as if on the host.

For read-only commands (`zpool status`, `zfs list`, `zpool scrub`) the two are
equivalent. The difference bites for commands that **create a mount**: discovery's
`zfs create`/`zfs clone` auto-mount the new dataset; an enabled csi-node runs
`mount`/`mkfs`.

Field finding (Talos, single storage node, pool at `/var/mnt/spinning-archive`):
with `discovery.hostExec.mode: chroot`, **every NFS (filesystem) PVC dataset was
left `mounted no` on the host**. `zfs create` auto-mounted each dataset inside the
discovery pod's namespace under `/host`, that mount never propagated to the host, and
it vanished when the pod restarted. Reads/writes to the "mounted" path (via the NFS
export and via the toolbox `/host` path) therefore landed in the **parent** dataset —
data silently written to the wrong dataset, child `USED` staying at 96K. zvols
(NVMe-oF) were unaffected (block export, no filesystem mount).

Why chroot cannot be fixed on Talos: escaping the pod requires the `/host` volume to
be `Bidirectional` (rshared) **and** the host source to be a shared mount. The
discovery `/host` source is `hostPath: /`. The Talos kubelet only propagates paths
declared in `machine.kubelet.extraMounts` (here only `/var/mnt/spinning-archive`,
`rshared`); `/` is not — and rsharing the entire root into the kubelet is
impractical. So `Bidirectional` either fails pod startup (non-shared source) or, as
observed, creates the mount but leaves it trapped.

> **Correction (2026-11, ADR-0046):** the `extraMounts` premise is wrong. Talos
> always binds `/var/mnt` into the kubelet, and pod hostPath sources are resolved
> in containerd's mount namespace, not the kubelet's. The observation above
> stands; its exact root cause on Talos was not re-examined, and the decision
> below is unchanged. Likewise "the pool path Talos already shares via
> `extraMounts`" below should read "the pool path, which is shared on the host".

### Decision

Default `hostExec.mode` to **`nsenter`** for every component that uses host-exec
(`discovery`, `csiNode`, `toolbox`; the scrub CronJob follows `discovery.hostExec`).
`nsenter` creates the mount **directly in the host's mount namespace**, under the
pool path Talos already shares via `extraMounts`, so it propagates to the NFS server
pod and consumers with no `/host` volume, no Bidirectional plumbing, and no
whole-root rshare. `chroot` remains selectable but is documented as **read-only-safe
only**, and as **incorrect on Talos for any mount-creating operation**.

### Alternatives considered

- **Keep `chroot` default + `Bidirectional` `/host` (the prior guard).** Rejected: it
  only works where host `/` is rshared, which is not the case on Talos and cannot be
  arranged cleanly; it fails loudly (pod won't start) or, worse, silently traps the
  mount. It also mounts the entire host root Bidirectional — heavy and risky.
- **Per-pool `hostPath` at the pool mountpoint with in-container Bidirectional.**
  Rejected for the generic agent: discovery/csi-node don't know the pool path a
  priori, and it would still require bundling matching ZFS userspace in-image.
- **Bundle ZFS userspace in the image and mount in-container (drop host-exec).**
  Rejected per the ADR-0003 rationale: in-image tools drift from the host ZFS kernel
  module version; host-exec exists precisely to avoid that drift.
- **`nsenter` only for discovery, keep `chroot` for the toolbox (`/host` browse).**
  Partially valid — chroot is fine for the toolbox's read-only use — but a `zfs mount`
  run from a chroot toolbox silently fails to affect the host, a footgun. We default
  the toolbox to `nsenter` for correctness and document that browsing moves to
  `toolbox.datasetMountRoot` or `nsenter -t 1 -m -- ls`.

### Consequences

- Dynamically provisioned NFS datasets mount on the host and export correctly on
  Talos out of the box; the silent "data lands in the parent" class is closed for new
  provisioning.
- All host-exec pods now request `hostPID: true` (already required for nsenter) — an
  acceptable posture for privileged, node-local storage agents.
- The toolbox no longer bind-mounts `/host` by default (that volume is chroot-only).
  Browse dataset mountpoints via `toolbox.datasetMountRoot` (may be a parent of the
  pool mountpoint) or `nsenter -t 1 -m -- ls`.
- **Not retroactive:** the reconciler is idempotent-create, so switching an existing
  cluster to `nsenter` fixes *future* provisioning only. Datasets already created
  under `chroot` remain unmounted until explicitly `zfs mount`-ed in the host
  namespace, and any data written into a parent while a child was unmounted is
  shadowed once the child mounts and must be reconciled by hand.
- `chroot` stays available for non-Talos hosts / read-only use; the chart values and
  known-pitfalls class 15 carry the warning.

---

## ADR-0015 — Provision-time POSIX root ownership for filesystem datasets via `uid`/`gid`/`mode` parameters

**Status:** Accepted (2026-07-27) · **Scope:** `internal/csi/params.go` (new `uid`/`gid`/`mode` params), `internal/csi/controller.go` (`volumeSpec`), `api/v1alpha1/zfsdataset_types.go` (`FilesystemConfig.UID/GID/Mode`), `internal/zpool/zfs.go` (`ZFS.ApplyOwnership`), `internal/controller/zfsdataset_controller.go` (apply-once at create) · **Builds on** the three-layer parameter inheritance (ADR-0002) and complements the Helm `fsGroupPolicy`/`--default-fstype` fix (see [known-pitfalls.md](known-pitfalls.md) class 14).

### Context

Kubernetes applies a pod's `securityContext.fsGroup` by recursively `chown`-ing the
volume at mount time — but **only for single-node (RWO) block volumes** whose PV
carries an `fsType`. For an NFS (RWX) volume kubelet deliberately skips fsGroup: a
recursive chown of a shared export is expensive and semantically wrong (many pods,
possibly many nodes, share the tree). So a freshly provisioned NFS dataset is always
`root:root 0755`, and a non-root workload cannot write to it without a manual
`chown` on the server. There was no way to say "this share should be owned by uid
1000" at provision time.

fsGroup solves the block case; it cannot solve the share case. The share case has to
be handled **server-side, once, at creation**.

### Decision

Introduce three optional CSI parameters — `uid`, `gid`, `mode` — that set the POSIX
ownership and permission bits of a **filesystem (nfs) dataset's root**, applied
exactly once immediately after the dataset is created:

1. **Filesystem-only.** The params are parsed only when the resolved dataset type is
   `filesystem`. For `nvmeof` (block) they are **silently ignored**, not rejected, so
   a cluster-wide default (set in the provisioner `defaultParameters` layer) does not
   break block provisioning. Block ownership is a fsGroup concern, not ours.

2. **Inherited + PVC-overridable.** They flow through the existing three-layer
   inheritance (`defaults → StorageClass → PVC annotations`, ADR-0002), so an admin
   can set a cluster or StorageClass default and a PVC can override per-claim via the
   `param.simple-zfs-csi.io/{uid,gid,mode}` annotations. They are ordinary params,
   **not** StorageClass-only like `poolGUID`/`datasetPrefix`.

3. **Opt-in / backward compatible.** Unset means *do nothing* — no chown, no chmod —
   leaving the ZFS default (`root:root`, `0755`). Existing installs are unaffected.

4. **Apply-once at creation, never re-applied.** The reconciler calls
   `ZFS.ApplyOwnership` on the dataset mountpoint only in the create-absent branch,
   right after `create()` succeeds. It is **not** reconciled on every pass: the values
   are an initial seed, not an enforced invariant, so that a workload (or an admin)
   remaining free to re-chown files inside the share is never fought by the operator.
   A failure is logged at error level and sets the dataset status to `OwnershipFailed`;
   it is **not** retried (the next reconcile finds the dataset and carries on, overwriting
   that status), so the error log is the durable signal.

5. **Executed on the host, without host binaries.** `CLI.ApplyOwnership` calls
   `chown(2)`/`chmod(2)` on the mountpoint under `CLI.HostFS` (`HostExec.FSRoot()`:
   `/proc/<pid>/root` for nsenter), so the change lands
   on the real mounted filesystem in the host mount namespace, not the container's.
   An earlier version ran `chown`/`chmod` through `HostExec.BuildRunner`, which needs
   the binaries on the host; minimal hosts such as Talos ship neither them nor
   `/usr/bin/env`, so ownership was never applied there.

Validation: `uid`/`gid` must parse as non-negative integers; `mode` must be a valid
octal string (e.g. `0770`). Malformed values fail `CreateVolume` fast rather than
silently doing the wrong thing.

### Alternatives considered

- **Rely on fsGroup for NFS too.** Rejected: kubelet does not apply fsGroup to RWX
  volumes, and forcing it (via `--default-fstype` + `File` fsGroupPolicy on the
  shared export) would trigger an expensive, semantically wrong recursive chown that
  also fails under NFS `root_squash`. See known-pitfalls class 14.
- **Reconcile ownership on every pass (enforce as invariant).** Rejected: it would
  clobber legitimate in-share ownership changes made by the workload and add a
  recursive-chown cost on a shared tree on every reconcile. Seed-once matches the
  fsGroup mental model (set at provision, not policed).
- **A single `owner` string (`uid:gid:mode`).** Rejected in favour of three discrete
  params: they map cleanly onto the inheritance layers (a PVC can override just
  `gid`), onto `chown` vs `chmod`, and onto individual validation errors.
- **Name it `permissions` instead of `mode`.** Rejected: `mode` matches the POSIX /
  `chmod` / Kubernetes `defaultMode` vocabulary and is unambiguously the octal bits.

### Consequences

- NFS shares can be provisioned owned by an arbitrary uid/gid/mode without any manual
  server-side step, closing the gap fsGroup leaves for RWX volumes.
- The knobs are inert for block volumes and inert when unset, so the change is safe to
  ship on by default in the chart's commented defaults.
- Because ownership is seeded once, an admin who later changes the StorageClass
  `uid`/`gid`/`mode` will **not** see existing datasets re-chowned; only new datasets
  pick up the new default. This is intentional (see decision 4) and documented in the
  chart values.

---

## ADR-0014 — NVMe-oF DH-CHAP secret handling: uncached namespaced reads, immutable per-attach keys, rotate-by-reattach

**Status:** Accepted (2026-07-20) · **Scope:** `internal/controller/nvmeof_controller.go` secret read path (new `SecretReader` on `NVMeoFReconciler`, wired to `mgr.GetAPIReader()` in `cmd/nvmeof-controller`), and the operational contract for DH-CHAP key rotation · **Builds on** the NVMe-oF zero-trust per-attach DH-CHAP design (ADR-0011) and the incremental nvmet configfs reconcile (ADR-0009).

### Context

On the live cluster all three NVMe-oF volumes were stuck: `ZfsShare` never left
`Exporting`, the `NetworkExport` had no phase, the `ZfsShareAttachRequest` never went
Ready, and pods hung in `ContainerCreating` with `FailedAttachVolume … DeadlineExceeded`.
The NFS volume on the same pod attached fine. The nvmeof controller was spamming:

```
secrets is forbidden: User "system:serviceaccount:zfs-shares:…-nvmeof"
cannot list resource "secrets" in API group "" at the cluster scope
```

The reconciler read the DH-CHAP secret with the manager's **cached** client
(`r.Get(secret)`). Per ADR-0011 the secrets RBAC is intentionally a **namespaced
`Role`** (`-dhchap-reader`, least privilege). But a cached read is not a targeted
GET: the first Secret read through the cached client lazily starts a Secret
**informer**, which does a **cluster-wide LIST+WATCH** to populate its cache — and
that cluster-scoped list is exactly what the namespaced Role forbids. The informer
never synced, `dhchapKey()` never returned, the nvmet target was never programmed,
and the whole NVMe-oF attach chain stalled. csi-node was unaffected because its CSI
server uses a **direct (uncached)** client.

Investigating the fix raised two follow-on questions that turned into durable
contract: **(a)** can a DH-CHAP key be rotated while a volume is attached, and
**(b)** what happens to a mounted volume / its pod when the NVMe-oF connection dies.

### Decisions

1. **Read DH-CHAP secrets uncached, via `mgr.GetAPIReader()`.** `NVMeoFReconciler`
   gained a `SecretReader client.Reader` field set to the manager's API reader; only
   the `dhchapKey()` read uses it (falls back to the cached client when nil, for
   tests). This issues a **direct namespaced GET** to the API server — no informer,
   no cluster-wide LIST — so the existing namespaced `Role` is sufficient and no
   Secret type is ever cached. This matches how csi-node already reads the secret.
   RBAC was **not** broadened to a cluster-scoped ClusterRole: that would violate
   ADR-0011's least-privilege posture (a node-local component able to list every
   Secret in the cluster) to work around a client-caching detail.

2. **Do not watch the Secret / do not rotate the target key under a live client.**
   A Secret watch was rejected even scoped to the namespace. The nvmet configfs
   reconcile *is* incremental and would let us rewrite `hosts/<h>/dhchap_key` without
   disturbing an established association — but the Linux **host reconnects with the
   key it was given at connect time** (stored in the controller options; csi-node is
   not consulted on a kernel-level reconnect). So rotating the target key under a
   connected client is a latent footgun: the connection works until the first
   transport blip, then the kernel auto-reconnect presents the **old** key against
   the **new** target key → auth fails → controller lost → device dropped. A normally
   invisible blip becomes a permanent volume failure.

3. **DH-CHAP keys are per-attach and immutable; rotate by re-attach.** The operator
   mints one `dhchap-pvc-…` Secret per attachment and deletes it at detach; the key
   never changes during an attachment's lifetime. The correct rotation path is to
   **tear down and re-establish the attachment** (fresh connect re-reads the current
   Secret on both target and host), not to edit the Secret in place. Because the
   secret is immutable, an uncached read loses nothing (there is no update to react
   to) and a watch would fire ~never; drift after a node reboot is already handled by
   the controller rebuilding nvmet from the **watched** `NetworkExport`s on startup.

### Consequences

- **NVMe-oF attaches work under the namespaced Role.** No RBAC change, no cluster-wide
  Secret exposure; ADR-0011 least-privilege preserved. Requires rebuilding/redeploying
  the nvmeof image for the fix to take effect on a cluster.
- **Editing a `dhchap-pvc-…` Secret is unsupported and unsafe.** It does not
  re-key a live connection, and it will break the kernel's transparent reconnect for
  any client still connected with the old key. Rotate by re-attaching the volume.
- **Connection-death behavior (operational expectation).** On an NVMe-oF/TCP transport
  drop the host retries every `reconnect_delay` (~10 s) up to `ctrl_loss_tmo` (~10 min,
  kernel defaults, tunable). Within that window I/O **blocks** and recovery is
  transparent (reconnect re-auths with the connect-time key). If `ctrl_loss_tmo`
  expires the controller is removed, the block device disappears, and I/O fails with
  **EIO** → the filesystem goes read-only/errors. **kubelet does not health-check
  volume I/O**, so the pod is *not* auto-rescheduled — it keeps running on a broken
  mount until it is deleted/rescheduled (CSI then `NodeUnstage`→`NodeStage` and issues
  a fresh `nvme connect`) or a volume-touching **liveness probe** forces a restart. A
  container restart alone does not remount the volume. Recommendation: give NVMe-oF
  workloads a liveness probe that exercises the volume.
- **Future rotation, if ever needed,** would require a coordinated drain: quiesce/detach
  the client first, then reprogram the target, then reconnect — i.e. still re-attach,
  never an in-place edit under a live client.
- **Secret cleanup is finalizer-guaranteed, not best-effort.** `deleteDHChapSecret`
  runs in the last-detach reconcile, and the attach request's finalizer is released
  only after it succeeds — so a controller crash or transient error retries rather
  than orphaning the `dhchap-pvc-…` Secret. Residual leaks require manually
  force-deleting the attach request / stripping its finalizer, or a persistent
  `secrets delete` RBAC denial (which surfaces as a stuck `Terminating` object, not
  a silent leak).

---

## ADR-0013 — Host-command observability & strict dataset creation (parents via `ZfsDataset`, no `-p`)

**Status:** Accepted (2026-07-20) · **Scope:** new `internal/zpool.LoggingRunner` (wired into `cmd/zpool-discovery` + `cmd/csi-node`), Helm global `logLevel` on all six components, and the create-time behavior of the `ZfsDataset` agent · **Builds on** the `Runner` host-exec indirection (ADR-0003) and the `ZfsDataset` allocation CRD (ADR-0006).

### Context

A provisioning failure surfaced only as `dataset create failed: … parent does not
exist`, with no record of the exact command the agent ran against the host. Because
every `zfs`/`zpool` call is rewritten by `HostExec` (chroot/nsenter + the
version-matched host binary), the *effective* command line is invisible, and there
was no switch to turn on verbose tracing — so the failing invocation could not be
inspected.

Two questions fell out of the investigation: **(a)** how to make host commands
observable on demand, and **(b)** whether `zfs create` should auto-create missing
parent datasets with `-p` — the missing parent being the actual root cause.

### Decisions

1. **One command-logging wrapper at the `Runner` choke point.** `LoggingRunner(base
   Runner, log)` wraps the single `Runner` seam every ZFS/pool/mount/nvme call flows
   through and logs each invocation plus its outcome (duration, trimmed output or
   error) at **V(1) debug**. It is passed as the *base* to `HostExec.BuildRunner`, so
   it logs the **fully resolved** host command including the chroot/nsenter prefix
   and resolved binary path (e.g. `chroot /host /usr/sbin/zfs create tank/k8s/pvc-…`).
   Wired into the two long-running host-exec agents: `cmd/zpool-discovery` (runs
   `zfs create`) and `cmd/csi-node` (mount/nvme). Kept at debug, **not** error,
   on purpose: several ZFS calls fail by design (the `zfs get` existence probe
   returns `ErrNotExist` before a create), so logging every failure at error level
   would be misleading noise. The `Runner` indirection — originally introduced for
   testability — now doubles as the observability seam, so no per-call-site logging
   is needed.

2. **Debug logging is opt-in via a Helm `logLevel` value.** A global `logLevel`
   (default empty = info) renders `--zap-log-level=<level>` on all six components;
   the flag was already bound by controller-runtime's zap options but never surfaced
   in the chart. Each component takes a `<component>.logLevel` override that falls
   back to the global (so you can raise just the discovery agent, or lower one noisy
   component under a global debug). Off by default keeps logs quiet; `--set
   logLevel=debug` turns on full command tracing when hunting a problem.

3. **`zfs create` stays strict — no `-p`.** The agent creates a dataset only when its
   parent already exists. `-p` was rejected: it is implicit, and a typo in a
   StorageClass `datasetPrefix` would silently materialize a whole stray dataset tree
   (with inherited defaults) instead of failing. Strict create makes misconfiguration
   **fail loudly**, which is the safer default for a storage provisioner.

4. **Parents are declared, not implied — via `ZfsDataset`.** The prefix/namespace
   dataset is declared as its own `ZfsDataset` object, with explicit properties
   (quota, compression, mountpoint) rather than the defaults `-p` would inherit. This
   fits the existing declarative model (you already declare the pool and label the
   node). Ordering needs no orchestration: a child PVC dataset reconciled before its
   parent simply errors and requeues until the parent `ZfsDataset` exists (eventual
   consistency). Multi-level prefixes declare each level; the pool root always exists,
   so the common single-level prefix is trivial.

### Consequences

- Every host command is traceable on demand, in its fully-resolved chroot/nsenter
  form, without redeploying different images — and silent by default.
- Provisioning is fail-loud on a missing or mistyped parent; the parent dataset
  becomes a declarative prerequisite managed through the same CRD flow, with
  first-class properties.
- Trade-off accepted: admins must pre-declare each prefix dataset; the driver will
  never conjure parents. Having the operator auto-create a prefix `ZfsDataset` from a
  StorageClass `datasetPrefix` is a possible future convenience, deliberately
  deferred to keep creation explicit.

---

## ADR-0012 — Pool maintenance: operator-reconciled scrub CronJobs

**Status:** Accepted (2026-07-18); decisions 1 and 2 superseded by [ADR-0044](#adr-0044--scrubs-as-crds-zfspoolscrubjob-and-zfspoolscrubcronjob) · **Scope:** new `cmd/zpool-scrub` (bundled in the discovery image), operator `ScrubReconciler` + config ConfigMap, `ZfsPool` watch, Helm values + RBAC · **Builds on** the `ZfsPool` discovery/takeover model (ADR-0003).

### Context

ZFS pools need periodic `zpool scrub` (read-verify + repair-from-redundancy) as
routine maintenance. Requirements: configure it in `values.yaml`; surface each run
as a Kubernetes Job that succeeds or fails (so kube-state-metrics → Prometheus
alerting is trivial); run on the node that currently imports the pool; and follow
the pool automatically when it moves nodes (takeover).

The hard part is not the scrub — it is **node targeting**. A `zpool scrub` must run
where the pool is imported, but a `CronJob`'s pod template is static while a pool
can move. A plain chart-rendered CronJob would need a node-label indirection to
track the host. Instead we let the operator — which already watches `ZfsPool` and
knows `status.currentNode` — own the CronJob and re-target it.

### Decisions

1. **Config: an explicit per-pool list in values, rendered into an operator
   ConfigMap.** `maintenance.scrub.pools: [{ guid, schedule }]` (plus a top-level
   `enabled` and default schedule) is rendered into a ConfigMap the operator reads
   via `--scrub-config-file` (the operator's first config file; it was flags-only).
   Explicit list — not auto-all-pools — so the admin controls exactly which pools
   are scrubbed and at what cadence.

2. **The operator reconciles one CronJob per configured pool.** A `ScrubReconciler`
   in the operator ensures a `CronJob` named `scrub-<guid>` whose `jobTemplate` pins
   the pod via `nodeAffinity` on `kubernetes.io/hostname == ZfsPool.status.currentNode`
   (affinity, not raw `nodeName`, so node taints/tolerations still apply). It watches
   `ZfsPool` (re-pin on takeover) and the config ConfigMap (re-render on change).
   When the pool is `NODE_OFFLINE` or has no current node it sets the CronJob
   `.spec.suspend: true` rather than scheduling a doomed scrub. CronJobs carry a
   `pool-guid` label; the reconciler prunes those whose pool left the config or
   disappeared (a cluster-scoped `ZfsPool` cannot own a namespaced CronJob via
   ownerRef GC, so pruning is label-based).

3. **The scrub itself is a small host-exec binary, reusing the discovery image.**
   `cmd/zpool-scrub` resolves the pool GUID → name, runs `zpool scrub -w <pool>`
   (blocking), then parses `zpool status` and **exits non-zero on unrepairable
   errors / an unhealthy pool, zero on a clean scrub** — so the Job's success/failure
   is the scrub result. It reuses the discovery plane's `zpool.HostExec` (chroot/
   nsenter) and is bundled into the existing discovery image (no new image or CI
   matrix entry); the CronJob just overrides the container command. CronJobs use
   `concurrencyPolicy: Forbid` and `backoffLimit: 0` (a failed scrub is a signal, not
   a transient error to retry) and a long `activeDeadlineSeconds`.

4. **Observability via native Job status.** kube-state-metrics
   (`kube_job_status_failed`, `kube_cronjob_status_last_schedule_time`, …) is the
   monitoring surface — no bespoke exporter. Writing scrub results back to
   `ZfsPool.status` (last scrub time, repaired bytes, errors) is a deferred
   enhancement.

5. **Extensible to other maintenance later.** The same reconciler shape covers
   `zpool trim` (SSD maintenance) as a sibling task; this cut ships scrub only.

### Consequences

- The operator gains `batch/cronjobs` RBAC (namespaced) and a config ConfigMap; no
  new CRD, no new image (scrub rides the discovery image).
- Native CronJob scheduling + native Job pass/fail keep the Prometheus story simple
  and keep scheduling logic out of Go (the operator only reconciles the CronJob spec,
  not the cron ticks).
- Self-healing on takeover: the operator rewrites the affinity when a pool moves.
- A pool not listed in `maintenance.scrub.pools` is never scrubbed by the driver —
  intentional; the admin opts each pool in.

### Plan (→ [implementation-strategy.md](implementation-strategy.md) Step 13)

1. `internal/zpool`: `Scrub` + status parse (host-exec).
2. `cmd/zpool-scrub` binary; bundle it in the discovery image.
3. Operator `ScrubReconciler`: load config file, reconcile one CronJob per pool,
   pin via nodeAffinity, suspend-when-offline, label-prune.
4. Chart: `maintenance.scrub` values → operator ConfigMap; operator `cronjobs` RBAC;
   mount the config file.
5. Verify: unit tests (status parse → exit code, CronJob render/pin/suspend/prune),
   `helm template`; live scrub Job is the manual e2e.

---

## ADR-0011 — NVMe-oF zero-trust: per-attach host NQN + DH-CHAP

**Status:** Accepted (2026-07-18) · **Scope:** csi-node (authenticated connect), operator (attach reconciler), nvmeof aggregator + nvmet, `NetworkExport.nvmeof` spec, per-attach `Secret`, Helm · **Extends** ADR-0010; **completes** ADR-0005 for NVMe-oF.

### Context

ADR-0010 made NFS zero-trust by default (temporal + node-IP allow-list) but left
NVMe-oF **temporal-only**: the subsystem exists only while a node is attached, yet
`attr_allow_any_host=1` lets *any* initiator on the storage network connect, and
there is no in-band authentication. The goal is parity — NVMe-oF restricted to the
authorized consumer **and** password-authenticated with DH-CHAP, on by default.

Two facts shape the design. (a) The CSI attach call carries only the node *name*,
not an NVMe host NQN or key. (b) In nvmet the DH-CHAP key is an attribute of the
**host object** (`hosts/<nqn>/dhchap_key`) and `allowed_hosts` entries are symlinks
to it, so the key is **per host NQN**, and DH-CHAP is only enforced with
`attr_allow_any_host=0` + an explicit host object. A single node attaching several
volumes at once would, under one stable per-node NQN, share one key across all of
them — so rotating a key on a new attach would clobber sibling connections.

### Decisions

1. **Per-attach host NQN, derived — not published, not secret.** The effective host
   NQN is derived deterministically from `(nodeName, volumeID)` (a UUIDv5 →
   `nqn.2014-08.org.nvmexpress:uuid:<uuid>`). Both sides compute it independently —
   the **operator** from the attach request's node + volume, the **node** from its
   own name + the `volumeID` — so **nothing is published**: no `NvmeHost` CRD, and
   the node keeps writing *no* CRDs (ADR-0003 preserved). The node passes
   `--hostnqn=<derived>` **and a matching `--hostid=<uuid>`** (the same UUID) to
   `nvme connect`, so initiator and target agree and the NVMe spec's "one host id
   per NQN" rule is respected even though the node holds several distinct host NQNs
   at once (supported on the target kernel — verified on Talos 6.18). The NQN is an
   **identifier, not a credential** (it is derivable by anyone who knows the node
   and volume names).

2. **Per-attach — because the key is per host object.** Given fact (b), a unique
   host NQN per attach gives each attachment its **own** host object and therefore
   its own `dhchap_key`. This yields true per-attach key rotation (detach + reattach
   → new NQN → new key) with **no cross-impact** on a node's other live NVMe
   attachments. A stable per-node NQN could not.

3. **The NQN allow-list is the prerequisite for DH-CHAP, not a redundant layer.**
   nvmet enforces DH-CHAP only under `attr_allow_any_host=0` with an explicit host
   object carrying the key; the derived NQN is both the default-deny ACL *and* the
   configfs handle the key hangs off. So the two are complementary: NQN = identity
   (deterministic, nothing to distribute); the DH-CHAP key = the actual random
   secret. Making the NQN itself random would only add a second secret to ship for
   no gain.

4. **The DH-CHAP key is per-attach, operator-generated, and travels only in a
   `Secret`.** The operator generates a random key in the NVMe `DHHC-1` format,
   stores it in a Kubernetes `Secret` (owner-referenced by the `ZfsShareAttachRequest`
   for GC), and sets `NetworkExport.nvmeof.dhchapSecretRef`. The raw key never lands
   in a widely-readable CRD spec/status. Exactly two readers: the **storage-node
   nvmet aggregator** (writes it to the host object's `dhchap_key`) and the
   **consuming node** (passes it as `nvme connect --dhchap-secret`). Readiness gating
   (ADR-0010 §4) already guarantees the target is programmed before the node connects.
   The Secret's **data-key name is configurable** (operator flag
   `--nvmeof-dhchap-secret-key`, default `dhchap-key`) and is always recorded on the
   `NetworkExport` (`dhchapSecretKey`), so readers never assume a fixed key name.

5. **One-way DH-CHAP first; bidirectional later.** The initiator authenticates to
   the target (`dhchap_key`). Bidirectional (`dhchap_ctrl_key`, target authenticates
   back) is an opt-in follow-up, not in this cut.

6. **Enabled by default; degrades safely.** A chart flag
   `nvmeof.auth.dhchap.enabled` (default `true`) governs key generation and
   programming. NQN allow-listing is unconditional. With DH-CHAP off, NVMe-oF is
   still identity-restricted by the (guessable) NQN — weak but non-zero; DH-CHAP is
   what makes it a real boundary.

### Consequences

- NVMe-oF becomes zero-trust by default: default-deny by host NQN **and**
  password-authenticated, matching NFS's posture. Completes ADR-0005 for NVMe-oF.
- **No new CRD**, and the node stays CRD-free (ADR-0003 intact) — resolving toward
  per-attach rotation *removed* the `NvmeHost` moving part rather than adding it,
  because a per-attach NQN is derivable by both sides.
- New machinery: a shared host-NQN derivation helper (operator + node);
  `NetworkExport.nvmeof.{allowedHosts, dhchapSecretRef}`; operator key generation +
  `Secret` lifecycle; nvmet `dhchap_key` programming; node `--hostnqn` /
  `--dhchap-secret` connect flags; RBAC (operator: `secrets` create/delete; nvmeof
  aggregator + csi-node: `secrets` read).
- Talos-friendly: derived NQN needs no persisted host state; the key is ephemeral in
  a `Secret`.
- Exact `DHHC-1` key bytes (hash marker / optional CRC) are settled in code against a
  live target; unit tests mock the key. Live authenticated `nvme connect` is the
  manual e2e step.

### Plan (→ [implementation-strategy.md](implementation-strategy.md) Step 12)

1. Shared `HostNQN(nodeName, volumeID)` derivation helper (used by operator + node).
2. `NetworkExport.nvmeof.{allowedHosts, dhchapSecretRef}` fields.
3. Operator attach reconciler: set `allowedHosts` = derived NQN (default-deny); when
   DH-CHAP on, generate a per-attach key `Secret` (owner-ref the attach request) and
   set `dhchapSecretRef`.
4. nvmet: `attr_allow_any_host=0`, host object + `dhchap_key` from the `Secret`,
   link `allowed_hosts/<nqn>`.
5. csi-node: pass `--hostnqn` always; read the `Secret` and pass `--dhchap-secret`
   when a ref is set.
6. Chart: RBAC, `nvmeof.auth.dhchap.enabled`, wiring; `make manifests`.
7. Verify: unit tests (NQN derivation/default-deny, key gen + Secret lifecycle,
   nvmet dhchap programming, node connect flags); live authenticated `nvme connect`
   is manual.

---

## ADR-0010 — Attach-stage share lifecycle & zero-trust access control

**Status:** Accepted & implemented (2026-07-17) · **Scope:** CSI controller, csi-node (`CSIDriver`), operator, new `ZfsShareAttachRequest` CRD, `NetworkExport`/`ZfsShare` status · **Supersedes** ADR-0001 §2; **implements/extends** ADR-0005.

> **Implementation note.** Readiness is generation-gated using the existing
> `status.observedGeneration` fields rather than the mooted per-object
> `allowedClients` status: `ZfsShare` gained an `Exporting` phase and is marked
> `Bound` only once its child `NetworkExport` reports `Exported` for the current
> generation; the attach request is `Ready` only when its `ZfsShare` is `Bound`
> at `observedGeneration >= generation`. NVMe-oF host-NQN allow-listing is
> deferred (decision 3 ref-counting only exercises for NFS RWX), so an NVMe-oF
> share is temporal-only for now: it exists solely while its single consumer is
> attached, with allowed hosts left open.

### Context

ADR-0005 accepted "move access control to the attach stage" but kept the
provision-time share (ADR-0001 §2). Revisiting: a share created at `CreateVolume`
sits there exposed (or dormant-but-present) for the volume's whole life and only
gets *narrowed* when attaches arrive — the opposite of zero-trust. The intent is
that **nothing is exported until a specific node is authorized**, and the export
disappears again when the last consumer detaches. ADR-0001 §2's counter-argument
("shares work without a pod") is preserved by manual/static authoring, and its
stated reason for rejecting publish-time (node-side CRD writes needing RBAC) does
not apply here because the write happens **controller-side** at
`ControllerPublishVolume`. So ADR-0001 §2 is superseded; nothing breaks
technically.

### Decisions

1. **The share is lazy — created at attach, destroyed at last detach.**
   `CreateVolume` writes **only** the `ZfsDataset` (allocation). No `ZfsShare` at
   provision time. `DeleteVolume` deletes the `ZfsDataset` (and any stray
   `ZfsShare`, defensively). This supersedes ADR-0001 §2.

2. **Attach hook via `external-attacher`.** `CSIDriver.attachRequired: true` (both
   protocols — we use attach purely as the authorization hook, not for block
   map/lock). `ControllerPublishVolume(vol, node)` creates a
   `ZfsShareAttachRequest{vol, node}`; `ControllerUnpublishVolume` deletes it. The
   CSI controller stays thin: it only creates the request and polls its status.

3. **New `ZfsShareAttachRequest` CRD, aggregated declaratively in the operator.**
   One tiny object per `(volume, node)` attach. An operator reconciler aggregates
   the set per volume:
   - ≥1 request → **ensure `ZfsShare` exists**, `allowedClients` = resolve(each
     request's node) → compiles to `NetworkExport` as usual (ADR/THOUGHTS §7).
   - 0 requests → **delete the `ZfsShare`** (→ `NetworkExport` GC'd → export torn
     down).
   Ref-counting is free: the allow-list *is* the set of request objects. Each
   attach writes its **own** object (no read-modify-write contention on a shared
   allow-list field); a single leader-elected reconciler owns the `ZfsShare` write.

4. **Readiness bubbles up the chain; each reconciler reads only its neighbour.**
   `nfs`/`nvmeof` aggregator writes `NetworkExport.status` (applied allow-list +
   `observedGeneration`) → operator's `ZfsShare` reconciler reflects it into
   `ZfsShare.status` → operator's `ZfsShareAttachRequest` reconciler reflects
   "is my node applied?" into `ZfsShareAttachRequest.status` →
   `ControllerPublishVolume` polls **that** status before returning success (so the
   subsequent `NodePublish` mount finds a live export). Readiness is
   **generation-gated** (report the applied set and/or `observedGeneration`) so a
   stale "ready" from before this node was added can never satisfy the wait. This
   keeps RBAC minimal (the CSI controller reads only the request) and matches the
   existing owner/watch layering.

5. **NVMe-oF is single-node only.** `RWX`/multi-node access modes on a zvol +
   filesystem = corruption (ext4/xfs are not cluster filesystems). `CreateVolume`
   **and** `ValidateVolumeCapabilities` reject any `MULTI_NODE_*` access mode when
   `protocol == nvmeof` (`InvalidArgument`), sitting next to the existing
   `Block + nfs` rejection. NFS remains the only RWX path. Consequence: an NVMe-oF
   volume always has exactly one attach request, so its share lifecycle is the
   trivial create-on-attach / delete-on-detach case; the ref-counting in decision
   3 only ever exercises for NFS RWX.

   **Defended, not merely assumed (added later).** The "exactly one attach
   request" invariant can be transiently violated by a forced pod move (the
   attach-detach controller may attach node B before node A detaches). Two guards
   keep a zvol single-node: `ControllerPublishVolume` returns `FailedPrecondition`
   if the volume is already published to another node (`attachedNode`), and the
   operator aggregator exports a zvol to exactly one node — the oldest attach
   request wins, and a losing request stays not-ready (`oldestAttachNode`). See
   known-pitfalls.md class 13.

6. **Static provisioning asymmetry (documented, not a blocker).** Kubernetes has
   **no in-tree NVMe-oF volume plugin** (only `nfs`, `iscsi`, `fc`). So the "bypass
   the driver with a native PV" path exists for **NFS** (`spec.nfs`) but **not**
   for NVMe-oF. Static NVMe-oF uses a **static CSI PV** (`spec.csi` + `volumeHandle`
   + `volumeAttributes = { poolGUID, dataset, protocol }`); the node plugin does the
   `nvme connect`. The admin pre-creates the zvol (and optionally the
   `NetworkExport`/`ZfsShare`, or lets the attach flow create it).

### Consequences

- **Zero-trust:** no export exists until a node is authorized; the export is torn
  down when the last consumer detaches. Truest reading of THOUGHTS §20.
- **CSI controller stays a thin adapter:** it creates `ZfsDataset` (+ on attach a
  `ZfsShareAttachRequest`) and polls status; **all** reconcile/aggregation lives in
  the `operator`.
- **New machinery required:** `external-attacher` sidecar + `VolumeAttachment` RBAC;
  `ControllerPublish/Unpublish`; the `ZfsShareAttachRequest` CRD + its reconciler;
  status subresources on `NetworkExport`/`ZfsShare`/`ZfsShareAttachRequest`;
  `attachRequired: true` on the `CSIDriver`.
- **Fencing unchanged:** `NODE_OFFLINE` remains the *availability* gate (ADR-0003);
  attach adds an *authorization* gate — orthogonal.
- **Crypto auth (DH-CHAP / TLS-PSK) and NQN discovery** (THOUGHTS §20.3, §21) layer
  on top of this attach stage later; out of scope for the first cut.

### Plan (→ [implementation-strategy.md](implementation-strategy.md) Step 11)

1. Forbid `nvmeof` multi-node access modes in `CreateVolume` + `ValidateVolumeCapabilities` (small, self-contained; ship first).
2. `ZfsShareAttachRequest` CRD + `allowedClients`/status fields on `ZfsShare`/`NetworkExport`.
3. Stop creating `ZfsShare` in `CreateVolume`; add `ControllerPublish/Unpublish` creating/deleting the request; wait on request status.
4. Operator: attach-request aggregation reconciler (lazy create/GC the `ZfsShare`) + status bubble-up.
5. Chart: `external-attacher` sidecar, `VolumeAttachment` RBAC, `CSIDriver.attachRequired: true`.
6. Verify: unit tests (nvmeof RWX rejection, aggregation create/GC, status gating); e2e RWO NVMe + RWX NFS attach/detach.

---

## ADR-0009 — Clone/restore: `spec.source` on `ZfsDataset`, same-pool `zfs clone`

**Status:** Accepted (2026-07-17) · **Scope:** Step 10 — API, agent, CSI controller, Helm RBAC

### Context

The last parity capability is provisioning a volume *from* a snapshot (restore) or
*from* another volume (clone). CSI expresses both through
`CreateVolume.VolumeContentSource` (`Snapshot` or `Volume`), resolved by
`external-provisioner` from a PVC `dataSource`. ZFS implements both with
`zfs clone`, which is copy-on-write and — critically — **same-pool only** (a clone
must live in the pool of its origin snapshot).

### Decisions

1. **Clone rides the existing `ZfsDataset` ownership boundary.** `ZfsDatasetSpec`
   grows an optional `source { snapshot | volume }` (a logical path relative to the
   pool root). The CSI controller sets it; the agent, on the hosting node, runs
   `zfs clone` instead of `zfs create`. No new CRD, no CSI-plane ZFS work — the
   agent stays the only ZFS actor, exactly like allocation, expansion and snapshot.

2. **From a snapshot → direct clone; from a volume → snapshot-then-clone.** For a
   `volume` source the agent first takes a deterministic intermediate snapshot
   (`<src>@clone-<newName>`, idempotent) and clones that, since `zfs clone` only
   consumes snapshots. Sizing is left to the existing `ensureSize` step: the clone
   inherits the origin's size, then converges to the requested capacity (grow
   only), so no size arg is passed at clone time and `volblocksize` stays inherited.

3. **Same-pool + same-type are enforced in the controller.** A clone across pools
   is impossible in ZFS, so `CreateVolume` rejects a source whose `poolGUID` differs
   from the (StorageClass-fixed) target pool with `InvalidArgument`. It likewise
   rejects a type mismatch (e.g. restoring a filesystem snapshot into an nvmeof
   zvol), deriving the source type from the source `ZfsDataset`. The controller
   echoes the `content_source` in the response and advertises `CLONE_VOLUME`.

4. **No new sidecar; only RBAC.** Restore/clone are built into
   `external-provisioner`; the chart just adds `volumesnapshots` read access
   (gated on `snapshotter.enabled`) so the provisioner can resolve a snapshot
   `dataSource` into a `VolumeContentSource`.

### Consequences

- Cross-pool restore/clone is intentionally unsupported (would need
  `zfs send/recv`, a heavier copy) — acceptable for the base driver; can be layered
  later behind the same `spec.source`.
- `DeleteVolume` still `zfs destroy -r`s the dataset; a clone's origin snapshot is
  independent (a snapshot's own `ZfsSnapshot`/finalizer governs it), and ZFS
  refuses to destroy an origin while clones exist — surfaced as a delete error and
  retried, rather than silently corrupting data.
- Verified by unit tests (agent clone from snapshot and from volume; controller
  restore/clone happy paths + cross-pool and type-mismatch rejection). Live
  `kubectl apply` of a PVC with a snapshot/PVC `dataSource` is the manual e2e step.
  With this, the base CSI feature set (provision, expand, snapshot, clone/restore)
  is complete.

---

## ADR-0008 — Snapshots: `ZfsSnapshot` CRD, agent-owned `zfs snapshot`

**Status:** Accepted (2026-07-17) · **Scope:** Step 9 — API, agent, CSI controller, Helm chart

### Context

Snapshots complete the democratic-csi-class base feature set (after expansion,
ADR-0004). CSI drives them through `external-snapshotter` →
`CreateSnapshot`/`DeleteSnapshot`, keyed on a source volume. The taxonomy decision
(ADR-0006) already fixed a *separate* `ZfsSnapshot` CRD rather than a third
`ZfsDataset` type, because a snapshot has its own lifecycle (derive-from-source,
read-only, restore/clone) and never carries an export or an expand path.

### Decisions

1. **`ZfsSnapshot` mirrors the `ZfsDataset` ownership boundary.** Spec is
   `{ poolGUID, dataset, snapshotName, sourceVolume }`; the CSI controller creates
   it, and the per-node **agent** that currently hosts the pool takes
   `zfs snapshot <poolName>/<dataset>@<snapshotName>` idempotently and destroys it
   via a finalizer (`storage.simple-zfs-csi.io/zfssnapshot`). No CSI-plane ZFS
   work — the agent stays the only ZFS actor, exactly like allocation.

2. **Status carries the CSI reply fields.** The agent reads them straight from
   ZFS: `readyToUse` (snapshot exists), `creationTime` (the `creation` property),
   `restoreSize` (the `referenced` bytes — the minimum size to restore). The
   controller's `CreateSnapshot` waits for `readyToUse` (like `CreateVolume` waits
   for `Ready`), then maps status → `csi.Snapshot`.

3. **The snapshot id is the object name.** `CreateSnapshot.Name` becomes both the
   `ZfsSnapshot` metadata.name and the ZFS `@` short name; `sourceVolume` (the CSI
   source volume id = source `ZfsDataset` name) is stored for `ListSnapshots`
   reporting and idempotency checks. `DeleteSnapshot` deletes the object; the
   finalizer drives `zfs destroy`. `ListSnapshots` supports id/source filters with
   offset-based pagination and advertises `LIST_SNAPSHOTS` alongside
   `CREATE_DELETE_SNAPSHOT`.

4. **Snapshot CRDs + controller are a cluster prerequisite.** The chart ships the
   `csi-snapshotter` sidecar (`csiController.snapshotter.*`, on by default), its
   `volumesnapshotcontents`/`volumesnapshotclasses` RBAC, and an optional
   `volumeSnapshotClasses` values map, but **not** the upstream snapshot CRDs or
   the `snapshot-controller` (installed once per cluster, like Ceph CSI docs).

### Consequences

- No new ZFS actor and no absolute paths cross the CSI boundary; snapshots reuse
  the same GUID→pool→node resolution and host-exec seam as allocation.
- Restore/clone (`VolumeContentSource` in `CreateVolume`) is **Step 10** and not
  yet implemented; `ZfsSnapshot` already carries enough (`poolGUID` + `dataset` +
  `snapshotName`) for a future `zfs clone` to consume.
- Verified by unit tests (zfs `Snapshot` idempotency, agent reconcile create/
  destroy/host-scoping, controller CreateSnapshot/DeleteSnapshot/ListSnapshots);
  live `VolumeSnapshot` create/restore is the manual e2e step.

---

## ADR-0007 — Project identity: renamed to `simple-zfs-csi`

**Status:** Accepted (2026-07-17) · **Scope:** module path, API group, CSI driver name, PVC annotation prefix, Helm chart, image names

### Context

The project began as `zfs-shares`, a name that described only the original plane
(network-sharing pre-provisioned ZFS over NFS/NVMe-oF via the `NetworkExport`
CRD). It has since grown a full CSI plane (dynamic provisioning, expansion, and
soon snapshots/clone). "zfs-shares" no longer describes what it is — a
self-contained **CSI driver** for ZFS — and the "simple" qualifier positions it
against the heavier alternatives it replaces (democratic-csi + TrueNAS, Ceph).

### Decisions

1. **Rename the project to `simple-zfs-csi`,** sweeping every name domain uniformly
   (`zfs-shares` → `simple-zfs-csi`):
   - Go module: `github.com/hellivan/simple-zfs-csi`
   - API group: `storage.simple-zfs-csi.io` (all four CRDs, finalizers,
     `LeaderElectionID`)
   - CSI driver name: `simple-zfs-csi.io` (`CSIDriver` object + StorageClass
     `provisioner` + `--driver-name` default)
   - PVC annotation prefix: `param.simple-zfs-csi.io/`
   - Helm chart: `charts/simple-zfs-csi`
   - Container images: `simple-zfs-csi-<component>`.

2. **Collapse the two CSI image names.** A uniform `<prefix>-<component>` scheme
   would yield `simple-zfs-csi-csi-controller` / `simple-zfs-csi-csi-node` (double
   `csi`), so those two use `simple-zfs-csi-controller` / `simple-zfs-csi-node`
   (the Helm image helper takes an explicit `suffix` of `controller`/`node`). The
   `cmd/` dirs and `build/*.Dockerfile` names stay `csi-controller`/`csi-node`
   (unambiguous internally).

### Consequences

- Breaking: the CRD API group and CSI driver name change, so this is not
  upgrade-compatible with any `zfs-shares` install — acceptable pre-1.0 (no
  production deployments).
- The on-disk repository directory is intentionally **not** renamed here (left to
  the maintainer to avoid breaking the active workspace path); it has no code
  impact.
- CRD manifests were regenerated (`make manifests`) so the group rename is
  authoritative in the generated YAML, not just hand-edited.

---

## ADR-0006 — CRD taxonomy: `ZfsDataset` (fs+zvol) vs a separate `ZfsSnapshot`

**Status:** Accepted (2026-07-17) · **Scope:** API types, CSI controller, agent

### Context

The allocation CRD was originally named `ZfsVolume` with `type: filesystem|volume`.
That overloads "volume": in CSI it means any PV, but in ZFS it means specifically
a *zvol*, so `ZfsVolume{type: volume}` reads as "a ZFS volume of type volume." It
also made the upcoming snapshot object look arbitrary — why does one CRD unify
filesystem+volume while a snapshot is a different CRD?

### Decisions

1. **Rename `ZfsVolume` → `ZfsDataset`** with `type: filesystem | volume`. "Dataset"
   is ZFS's own umbrella term ([api-conventions.md](api-conventions.md) §3), and it
   makes `type: volume` unambiguously a zvol. `shortName` changes `zvol` → `zds`.

2. **Group CRDs by lifecycle, not by ZFS taxonomy.** Taxonomically a snapshot *is*
   a kind of dataset, but `filesystem` and `volume` share one lifecycle (allocate →
   size/quota → share → expand → destroy), while a snapshot has a different one
   (derive-from-source → read-only → restore/clone, never shared/published). So the
   live allocation is `ZfsDataset`; a snapshot is a separate `ZfsSnapshot` (Step 9).

3. **The consumer model mirrors the `zfs` verbs:** `zfs create` a **dataset** →
   `zfs snapshot` it → `zfs clone` a snapshot into a new **dataset**. A snapshot
   never carries a filesystem/volume arm, an export, or an expand path, so folding
   it into `ZfsDataset` would mean an inert third `type` and `if type==snapshot`
   guards in every consumer — a separate CRD keeps each type's invariants clean.

### Consequences

- Breaking API rename (type, CRD `zfsdatasets`, finalizer
  `storage.simple-zfs-csi.io/zfsdataset`, CSI code, tests) — acceptable pre-1.0.
- `ZfsPool` stays as-is: Kubernetes names observed-infrastructure objects with
  plain nouns (`Node`, `CSINode`, `CSIStorageCapacity`); its empty spec already
  signals "discovered, not authored," so no rename is warranted.

---

## ADR-0005 — Access control and the CSI attach stage (direction)

**Status:** Accepted direction (2026-07-17), not yet implemented · **Scope:** CSIDriver, csi-controller, csi-node, `NetworkExport`

### Context

Today every share is effectively **public**: an NFS `NetworkExport` is exported
to the whole reachable network, and an NVMe-oF subsystem accepts any host NQN.
That is acceptable for the initial single-tenant bring-up but is **not** the end
state — we do not want any pod on any node able to mount any volume.

The driver currently sets `attachRequired: false` (ADR-0001/0003): there is no
controller-mediated attach step, because the node plugin does all reachability
work itself (`mount -t nfs` for NFS, `nvme connect` for NVMe-oF) and node-death
fencing comes from `ZfsPool.status.health == NODE_OFFLINE`, not from
`VolumeAttachment`. Ceph-RBD sets `attachRequired: true` for a genuine
map/lock/fence reason; our reason to (eventually) enable it is different but
compatible: **per-node access programming**.

The CSI attach stage — `ControllerPublishVolume(volume_id, node_id)` /
`ControllerUnpublishVolume`, tracked by `VolumeAttachment` objects and driven by
the `external-attacher` sidecar — is *controller-issued and node-parameterized*.
That is exactly the shape of "grant this specific node access to this volume,"
which is what access restriction needs.

### Decisions

1. **Keep `attachRequired: false` now.** No `ControllerPublishVolume`, no
   attacher, no `VolumeAttachment`. Simplicity while shares are trusted.

2. **NVMe-oF host allow-listing will move to the attach stage.** When we restrict
   NVMe-oF to specific consumers, we flip `attachRequired: true` and implement
   `ControllerPublishVolume` to add the consumer node's host NQN to the target
   subsystem's `allowed_hosts` (and `ControllerUnpublishVolume` to remove it),
   gated *before* `NodePublish`. This is the idiomatic CSI location for
   node-scoped access and gives us serialization + clean revoke for free.

3. **NFS allowed-clients live in the `NetworkExport` contract.** `NetworkExport`
   gains an allowed-clients field (NFS: CIDRs/IPs rendered into `/etc/exports`;
   NVMe-oF: host NQNs). Two ways to populate it, from coarse to fine:
   (a) **static policy** — allow the cluster node/pod CIDR, sourced from
   StorageClass/PVC params (simple, ship first); (b) **attach-driven** — the
   attach stage adds the specific consumer node's IP/NQN per publish (tightest,
   layered later). The executor (`nfs`/`nvmeof` controllers) stays generic; it
   only renders whatever allow-list the contract carries.

### Consequences

- Current simplicity is retained; access control is purely additive.
- Enabling attach later requires the `external-attacher` sidecar,
  `VolumeAttachment` RBAC, and `ControllerPublish/Unpublish` implementations —
  none of which exist today.
- `NetworkExport` grows an `allowedClients` field; it remains a ZFS-agnostic,
  node-local executor contract (an admin can still author one directly).
- Fencing semantics are unchanged: `NODE_OFFLINE` remains the availability gate;
  the attach stage would add an *authorization* gate, not replace fencing.

---

## ADR-0004 — Volume expansion: spec-driven size convergence, online grow

**Status:** Accepted (2026-07-17) · **Scope:** CSI controller + node, agent reconciler, Helm chart

### Context

democratic-csi-class parity starts with online volume expansion. A PVC edit that
requests more capacity flows through `external-resizer` →
`ControllerExpandVolume` → (for block) `NodeExpandVolume`. The backing size lives
in the `ZfsDataset` spec (`filesystem.quota` → ZFS `refquota`, `volume.size` → ZFS
`volsize`), which the per-node agent already owns. Expansion should reuse that
ownership rather than have the CSI plane touch ZFS directly.

### Decisions

1. **Expansion is spec convergence, not a special path.** `ControllerExpandVolume`
   only bumps the `ZfsDataset` spec size (retrying on conflict with the agent's
   status writes) and waits for the agent to observe it
   (`status.observedGeneration >= target`). The agent's reconciler gained an
   `ensureSize` step that runs on every reconcile: filesystem → `zfs set refquota`
   (grows or shrinks the cap), zvol → `zfs set volsize` (**grow only**, never
   shrink — shrinking a zvol under a live filesystem is unsafe). This also makes
   quota drift self-heal, not just explicit expands.

2. **`NodeExpansionRequired` follows the protocol.** NFS/filesystem quotas take
   effect the instant `refquota` is set, so no node work is needed
   (`NodeExpansionRequired: false`). A zvol grow only changes the target; the
   initiator must rescan the namespace and grow the on-device filesystem, so
   `NodeExpansionRequired: true`. `NodeExpandVolume` runs `nvme ns-rescan` then
   `resize2fs`/`xfs_growfs`; raw-block volumes stop after the rescan (no fs), and
   an NFS volume (no `NetworkExport` NQN) is a no-op.

3. **`volsize` alignment.** ZFS requires `volsize` to be a multiple of
   `volblocksize`, so the agent rounds the requested bytes up to the volume's
   block size (default 16 KiB) before `zfs set`.

4. **Online capability.** The controller Identity advertises
   `VOLUME_EXPANSION: ONLINE`; the controller service advertises `EXPAND_VOLUME`;
   the node service advertises `EXPAND_VOLUME`. Helm gains the `external-resizer`
   sidecar (`csiController.resizer.*`, on by default) plus RBAC for
   `persistentvolumeclaims/status` and `persistentvolumes` update. StorageClasses
   opt in per class with `allowVolumeExpansion: true`.

### Consequences

- No new CRD; expansion rides the existing `ZfsDataset` ownership boundary — the
  CSI plane stays a thin CRD adapter and only the agent runs ZFS.
- Shrinking is intentionally unsupported for zvols (and Kubernetes forbids PVC
  shrink anyway); filesystem `refquota` can still be lowered by editing the spec.
- Live `resize2fs`/`xfs_growfs` over NVMe-oF is the manual verification step (not
  unit-tested); unit tests cover the controller size-bump + node rescan/resize
  dispatch and the agent's `ensureSize` for both types.

---

## ADR-0003 — CSI node plugin: routing-only publish, NODE_OFFLINE fencing, protocol dispatch

**Status:** Accepted (2026-07-17) · **Scope:** Step 7 (`cmd/csi-node`), Helm chart

### Context

The node plugin is a privileged DaemonSet on every node. The controller
(ADR-0001) returns only a routing `volume_context = { poolGUID, dataset,
protocol }` — never an absolute path — so the node must resolve the real mount
target itself, at publish time, from live cluster state. It writes no CRDs.

### Decisions

1. **Routing resolved from `ZfsPool.status` at publish time.** `NodePublishVolume`
   loads the `ZfsPool` by `zpool.ResourceName(poolGUID)` (the same GUID→object
   mapping the operator uses) and reads `CurrentIP`, `BaseMountPath`, `PoolName`
   and `Health`. Resolving per-publish (not from a cached path) means pool
   takeover to a new node is picked up automatically on the next mount.

2. **NODE_OFFLINE fencing.** If `status.health == NODE_OFFLINE` (or there is no
   `CurrentIP`), publish fails `FailedPrecondition` with a clear message rather
   than mounting a stale/dead target. This is the node-side half of the watcher's
   fencing: the watcher marks the pool offline, the node refuses to mount it.

3. **`protocol` dispatches the publish mechanism; `volumeMode` is orthogonal.**
   - `nfs` → `mount -t nfs <CurrentIP>:<baseMountPath>/<dataset>` (filesystem
     only; block mode is rejected — mirrors the controller's rule).
   - `nvmeof` → `nvme connect` to `<CurrentIP>:<nvmePort>` for the export's NQN,
     then: filesystem mode → `mkfs` if unformatted + mount (fs-on-zvol); block
     mode → bind-mount the raw device node.
   The NVMe-oF subsystem NQN is read from the child `NetworkExport.status.NQN`
   (falling back to `spec.nvmeof.nqn`); an absent/empty NQN yields
   `FailedPrecondition` ("export not ready"), which naturally gates publish on the
   operator having rendered and the aggregator having configured the export.

4. **Privileged host operations behind a `NodeMounter` interface.** All mounts,
   `mkfs`, and `nvme connect/disconnect` go through
   [internal/csi/mount.go](../internal/csi/mount.go) `NodeMounter`, with a
   host-exec-aware command runner (`chroot`/`nsenter`, reusing the discovery
   plane's `zpool.HostExec`). The interface lets the routing logic be unit-tested
   with a fake (no real host). The node image bundles `nfs-common` + `nvme-cli` +
   `util-linux` + mkfs helpers so in-container mounting works by default;
   `--host-exec-mode` switches to the host's binaries (e.g. Talos).

5. **Publish-only (no stage/unstage).** The plugin advertises no optional node
   capabilities and does all work in `NodePublishVolume`/`NodeUnpublishVolume`.
   Publish is idempotent (an already-mounted target returns success). Unpublish
   unmounts, removes the target, and best-effort `nvme disconnect`s.

6. **Deployment.** DaemonSet (plugin + `node-driver-registrar` sidecar) with
   `hostNetwork` (to reach the storage node's NFS/NVMe endpoints), a
   `Bidirectional`-propagated `<kubeletDir>/pods` mount, the plugin/registration
   socket dirs, and `/dev`. The shared `CSIDriver` object (ADR-0001 render,
   `attachRequired: false`) covers both planes; the same driver name ties the
   registrar registration to the controller's provisioner.

### Consequences

- The node never learns an absolute path from the controller and never writes
  CRDs; its only inputs are the `volume_context` and read-only `ZfsPool` /
  `NetworkExport` status.
- A pool that has moved or died is fenced cleanly at mount time.
- `csi-sanity` node tests and live NFS + NVMe-oF pod mounts are the manual
  verification steps (not unit-tested); the fake-mounter unit tests cover routing,
  fencing, protocol dispatch, idempotency and unpublish.

---

## ADR-0002 — `poolGUID` and `datasetPrefix` are StorageClass-only

**Status:** Accepted (2026-07-17) · **Scope:** Step 6 (`cmd/csi-controller`), Helm chart

### Context

ADR-0001 defined a three-layer parameter inheritance chain (provisioner defaults
< StorageClass parameters < PVC annotations). Two of those keys select *where*
data lands: `poolGUID` picks the physical ZFS pool, and `datasetPrefix` scopes
the dataset namespace within it. If either could be set from the defaults layer
or, worse, from a PVC annotation, then:

- a cluster-wide default could silently route volumes to the wrong pool; and
- a namespace tenant authoring a PVC could redirect provisioning onto another
  pool or escape its dataset prefix — a tenancy/isolation hole.

### Decisions

1. **`poolGUID` and `datasetPrefix` are StorageClass-only.** They are honoured
   *only* from `CreateVolumeRequest.Parameters` (the StorageClass layer). If they
   appear in the provisioner-defaults layer or in the PVC-annotation layer they
   are dropped during resolution. Implemented as `storageClassOnlyParams` in
   [internal/csi/params.go](../internal/csi/params.go); other keys (`protocol`,
   `volblocksize`, `property.*`) keep the full
   inheritance chain.

2. **No default `poolGUID`.** There is no cluster-wide default pool. Every
   StorageClass must name its pool explicitly; `poolGUID` remains required, so a
   StorageClass that omits it fails `CreateVolume` with `InvalidArgument`. The
   Helm `csiController.defaultParameters` value therefore must not carry
   `poolGUID`/`datasetPrefix` (documented inline in `values.yaml`).

3. **StorageClasses are declared in the Helm chart.** `values.yaml` exposes a
   `storageClasses` list (empty by default — the chart installs none), rendered by
   `templates/storageclasses.yaml`. Each entry carries a `name` and sets
   its own `parameters` (including the required `poolGUID` and optional
   `datasetPrefix`), `reclaimPolicy`, `volumeBindingMode`, etc.

### Consequences

- Pool routing and dataset scoping are fixed by cluster administrators at
  StorageClass-authoring time and cannot be overridden by PVC authors.
- `defaultParameters` stays useful for genuinely global, safe defaults
  (`protocol`, ZFS `property.*`), not placement.
- Tests cover the restriction: `TestResolveParameters_StorageClassOnly` and the
  updated `TestCreateVolume_PVCAnnotationsOverride` assert the SC-only keys ignore
  the defaults/annotation layers while non-restricted keys still inherit.

---

## ADR-0001 — CSI controller: provisioning model, protocol/type/volumeMode axes, parameter inheritance

**Status:** Accepted (2026-07-16) · **Scope:** Step 6 (`cmd/csi-controller`)

### Context

The CSI controller is a thin, unprivileged gRPC adapter driven by
`external-provisioner`. It must turn a PVC into the ZFS-centric CRDs
(`ZfsDataset` + `ZfsShare`) and never returns an absolute path — only a
`volume_context`. Several forks needed pinning before implementation.

### Decisions

#### 1. Pool selection — fixed per StorageClass

`spec.poolGUID` is taken from a StorageClass parameter (resolvable via the
inheritance chain below); one StorageClass targets one pool. No scheduler /
free-space picking and no CSI topology awareness in this step.

- Rationale: deterministic, no placement logic, matches the GUID-keyed routing
  model already in place. Scheduling across a pool set can be layered later
  without changing the CRD contract.

#### 2. `CreateVolume` creates **both** `ZfsDataset` and `ZfsShare` (provision-time share)

> **Superseded by ADR-0010 (attach-stage zero-trust share lifecycle).** The share
> lifecycle moved to the attach stage: `CreateVolume` now writes only the
> `ZfsDataset`; the `ZfsShare` is created on demand at `ControllerPublishVolume`
> via a `ZfsShareAttachRequest` (aggregated by the operator) and torn down on
> unpublish. The provision-time-share reasoning below is retained for history.

`CreateVolume` writes the `ZfsDataset`, waits for it to reach `Ready`, writes the
`ZfsShare`, and returns `volume_context = { poolGUID, dataset, protocol }`.

- CSI does **not** require creating an export in `CreateVolume`; its only hard
  contract is "provision storage, return `volume_id` (+ optional
  `volume_context`)." Two patterns were considered:
  - **Provision-time share (chosen):** export exists for the volume's whole
    lifetime; `NodePublish` just mounts. Keeps every CRD write in the
    unprivileged, cluster-scoped controller; the node plugin stays "dumb";
    GUID-routed shares work even with no consuming pod.
  - **Publish-time share (rejected for now):** export created per consuming node
    at `NodeStage`/`NodePublish`, torn down on unstage. Tighter security but the
    node plugin needs RBAC to write `ZfsShare`/`NetworkExport`, and shares stop
    working without a pod.
- NVMe-oF host allow-listing starts permissive on the storage network and can be
  tightened later — a security refinement, not an architecture change.

#### 3. ZFS `type` and Kubernetes `volumeMode` are independent axes

- **`protocol` fixes the ZFS `type`** (hard technical constraint):
  - `nfs` ⟹ `filesystem` dataset (only a filesystem can be NFS-exported);
  - `nvmeof` ⟹ `volume`/zvol (only a block device can be NVMe-oF-exported).
- **`volumeMode` is orthogonal and resolved by the node plugin (Step 7):**
  - `nfs` → always a mounted filesystem.
  - `nvmeof` + `volumeMode=Filesystem` → node connects the zvol, `mkfs` if empty,
    mounts it → **filesystem PVC on a zvol** (e.g. databases).
  - `nvmeof` + `volumeMode=Block` → node exposes the raw connected block device.
- Only rejected combination: `volumeMode=Block` + `protocol=nfs`.
- Consequence: the controller derives `spec.type` from `protocol` alone; it does
  **not** read `volumeMode` to pick the ZFS type. This supports both "media on an
  NFS filesystem" and "database filesystem on a zvol" from the same driver.

#### 4. Parameter inheritance — three flat layers, no templating

Parameters resolve into a single `map[string]string` (later layer wins), then
parse into the CRD specs. Deliberately simpler than democratic-csi templating.

1. **Provisioner defaults** — a YAML map in a ConfigMap the controller reads
   live from the API per `CreateVolume` (`--default-parameters-configmap`,
   sourced from Helm values; originally a mounted `--default-parameters-file`,
   later switched to a live API read so edits need no restart and nothing is
   mounted).
2. **StorageClass `parameters`** — arrive in `CreateVolumeRequest.Parameters`.
3. **PVC annotations** — `external-provisioner` runs with
   `--extra-create-metadata`, which injects
   `csi.storage.k8s.io/pvc/{name,namespace}`; the controller fetches that PVC and
   overlays annotations prefixed `param.simple-zfs-csi.io/<key>`.

Resolved keys (all optional except `poolGUID` and `protocol`, which must resolve
from some layer). `poolGUID` and `datasetPrefix` are **StorageClass-only** — see
[ADR-0002](#adr-0002--poolguid-and-datasetprefix-are-storageclass-only):

| Key | Applies to | Notes |
|-----|-----------|-------|
| `poolGUID` | ZfsDataset/ZfsShare | required; **StorageClass-only**; fixed per StorageClass |
| `protocol` | both | `nfs`\|`nvmeof` → derives ZFS `type` |
| `datasetPrefix` | ZfsDataset | **StorageClass-only**; final `dataset = <prefix>/<pv-name>` |
| `volblocksize` | zvol only | |
| `nfsClients` | ZfsShare | comma list, e.g. `10.0.0.0/8:rw` |
| `nvmeofAllowedHosts` | ZfsShare | comma list of host NQNs (empty = allow-all) |
| `property.<zfsprop>` | ZfsDataset | pass-through to `spec.properties` |

> Note: `nfsClients` and `nvmeofAllowedHosts` were later removed (ADR-0010/0011);
> client allow-lists and host NQNs are now derived per attach, not supplied as
> parameters.

Capacity: `CreateVolumeRequest.capacity_range` maps to the zvol `spec.volume.size`
and to the filesystem `spec.filesystem.quota`.

#### 5. `DeleteVolume`

Deletes the `ZfsShare` and `ZfsDataset` CRDs; finalizers on the agent/operator
drive the actual teardown (`zfs destroy`, export removal). The controller does no
direct ZFS or export work.

### Consequences

- The node plugin (Step 7) only needs `ZfsPool.status` + the `volume_context`; it
  never writes CRDs and never learns an absolute path from the controller.
- `ControllerExpandVolume` and snapshots remain optional, layered later.
- The controller stays a replaceable adapter: all reconciliation lives in the
  agent (`ZfsDataset`) and operator (`ZfsShare → NetworkExport`).
