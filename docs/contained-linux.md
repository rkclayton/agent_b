# Contained permissions on Linux

Decision, 2026-12-23. Linux offers Ask and Skip. Contained remains Windows-only by the operator's decision (12:13, “Nah”). The Contained control is hidden on Linux and the server rejects requests to enable or select it. The four other L6 parity features were accepted for release.

## Tested on Ubuntu 24.04 under WSL

The tests used disposable folders, fixture contents and unprivileged Linux namespaces. No production files, ACLs, users or services were changed.

| Experiment | Observed result |
|---|---|
| `unshare -Ur true` and a Bubblewrap sandbox | Unprivileged user namespaces worked. The sandbox could write its bound workspace and could not read the ungranted fixture folder. A second sandbox with the approved folder bound could read it. |
| Direct `nsenter` from the parent into the running sandbox | Joining the mount namespace was refused with `EPERM`. Passing an `O_PATH` directory descriptor did not help. |
| Supervisor in its own user and mount namespaces (`unshare -Urm`) | The supervisor could create a private bind mount, clone it with `open_tree`, pass its descriptor into the sandbox's mount namespace and attach it with `move_mount`. With no open handles, closing the mount descriptor and unmounting worked. The same sandbox process observed hidden, granted, then hidden. |
| Revoke while a sandbox child retained a directory descriptor | Normal unmount returned `EBUSY`. Lazy unmount succeeded but the original child could still read the fixture through its retained descriptor. The child observed hidden, granted, then retained access. |

The last experiment rules out the tested mount-lease design for Contained. Its one-call folder grant must expire even while managed background processes remain alive. Detaching the mount removes the ordinary pathname but does not invalidate a directory descriptor the process still holds. Terminating that process on revocation would change the existing run and process contract, which the operator did not authorize.

## The alternative considered

A dedicated restricted Linux account with a privileged ACL lease helper could implement the restricted-identity contract more closely. This would require installing an OS account without interactive login, a local service under that identity, an authenticated local connection to agent_b, and a narrowly privileged helper to grant and revoke filesystem permissions. The helper would need to verify the requesting user's authority to grant a folder, protect the application's data and credential roots, journal and recover leases, handle inheritance for existing and newly created files, and remove only its own ACL entries. The service would have to retain managed-process ownership and respect the existing once, chat and standing-folder grant semantics. A separate explicit Run as you approval would still be necessary.

This is a possible design, not an established Linux implementation. It would need proof that revocation prevents new access through retained directory descriptors, retains the existing process lifecycle, and leaves the operator's permissions unchanged. It would introduce an account, service and privileged filesystem helper on the user's machine. The operator declined that installation. No Linux containment service, helper, account or substitute control is shipped.
