# Evolvent LFS login and personal Tokens

For end users and operators, start with the [中文使用指南](../docs/USER_GUIDE.zh-CN.md).

This Go service implements Casdoor / Feishu OIDC login, personal LFS Tokens and
an authenticated streaming proxy in front of the existing Rust Rudolfs service.
GitHub continues to store Git commits and LFS pointers. OSS stores the file data.

| Route | Behavior |
| --- | --- |
| `GET /login` | SSO login page; signed-in members continue to `/tokens` |
| `GET /tokens` | Current member's LFS Token management page |
| `GET /api/v1/auth/login` | Start OIDC authorization-code flow |
| `GET /api/v1/auth/callback` | Verify identity, establish session, redirect to `/tokens` |
| `GET /api/v1/me` | Current member or HTTP 401 |
| `POST /api/v1/auth/logout` | Revoke browser session; same-origin request required |
| `GET /api/v1/tokens` | List own Token metadata; no hashes or secrets |
| `POST /api/v1/tokens` | Create own Token; secret returned exactly in this response |
| `POST /api/v1/tokens/{id}/revoke` | Revoke own Token; another owner's ID returns 404 |
| `/api/{team}/{project}/…` | Token-authenticated proxy, including batch/upload/download/verify |
| `GET /healthz`, `GET /readyz` | Process health and configuration readiness |

## Configuration

Requires Go 1.26.2. See `.env.example`. Client ID and secret each support a direct
environment variable or its `_FILE` variant; configure exactly one. Prefer files
mounted from `rudolfs-oidc`. Credentials are never included in source or images.

Configure both `RUDOLFS_AUTH_TOKEN_DB` (e.g. `/data/tokens.db`) and
`RUDOLFS_AUTH_LFS_UPSTREAM` (e.g. `http://127.0.0.1:8081`)
to enable Token management and file proxying. Without both, file operations fail
closed and Token management is unavailable. Local development can use a loopback
Rudolfs upstream and a database in a private local directory. The listen address
defaults to `127.0.0.1:18091`; the public origin defaults to `https://lfs.evolvent.work`.

The SSO issuer defaults to `https://sso.evolvent.co`, organization `evolvent`.
The registered redirect is `https://lfs.evolvent.work/api/v1/auth/callback`.
Production requires HTTPS. Explicit `RUDOLFS_AUTH_ALLOW_LOCAL_HTTP=true` permits
loopback HTTP for local OIDC tests; it never permits an external HTTP issuer.

SSO uses browser-bound, one-time state, nonce and PKCE S256. ID-token signature,
issuer, audience, expiry and nonce are verified. Only members whose `owner` matches
the organization and who are neither forbidden nor deleted can sign in. Identity
is derived from issuer and subject, never display name.

## Personal LFS Tokens

Sign in, visit `/tokens`, and create a named Token valid for 7, 30 (default), or
90 days. The full secret appears only on creation; lists never return it again.
Revocation takes effect on subsequent file requests. Requests already streaming
when revoked can finish. Browser logout does not revoke personal Tokens.

Use username **`lfs`** and the Token as the HTTPS password. A Token is bound to its
SSO owner regardless of the shared Git username. Basic Auth is supported for Git
LFS; Bearer is also accepted for file operations. Browser cookies and LFS Tokens
cannot substitute for each other on management endpoints. Management mutations
require a valid browser session and matching Origin. Tokens are never accepted
from URL parameters. Portal responses use `Referrer-Policy: same-origin` so native
browser form POSTs retain their Origin; OIDC login/callback keep `no-referrer` to
protect authorization URLs. Opaque (`null`), missing and foreign origins remain
rejected for management mutations.

The first version grants **company LFS read/write across namespaces**. There is no
repository ACL or read-only scope yet. SSO account status is checked at browser
login; already-issued Tokens require explicit revocation or expiry if a member
leaves. Limits are 100 active and 1,000 lifetime records per user.

```sh
git lfs install
git config -f .lfsconfig lfs.url https://lfs.evolvent.work/api/team/demo
git lfs track "*.bin"
git add .lfsconfig .gitattributes
git commit -m 'Configure external LFS'
```

Keep credentials out of `.lfsconfig`, remote URLs and Git commits. Use the normal
Git credential manager for the LFS host; GitHub credentials stay on GitHub's host.
Existing large Git blobs require a separate migration; this setting applies to
files tracked by Git LFS.

## Storage and audit

Tokens use a transactional bbolt database containing SHA-256 hashes, owner identity,
name, creation/expiry and revocation time. It never stores raw Tokens. A database
open/read failure fails closed. Startup restores mode 0600 after Kubernetes fsGroup remounts. The database uses a single-writer file lock,
and synchronous commits. Use one replica, a Recreate strategy, and a persistent
**block-backed filesystem** (ext4/XFS), not NFS or OSS FUSE. Back up the volume;
use a consistent snapshot or bbolt transaction copy for an online database backup.
Losing the database invalidates Tokens. Never replace it with an emptyDir.

OIDC transactions and browser sessions remain in memory; browser sessions last
24 hours and restart signs users out. Cookies are host-only Secure/HttpOnly/
SameSite=Lax. Shared storage for both is required before scaling to multiple pods.

Audit logs include fixed callback outcomes, verified user ID/name, Token record ID,
and file-operation method. They exclude OAuth codes, state, nonce, session cookies,
Token secrets, raw URLs, request bodies and Authorization headers. Ingress access
logs for these routes are disabled to keep callback query strings out of logs.
The Rust storage container listens only on `127.0.0.1:8081` in the gateway Pod.
The legacy standalone deployment must remain scaled to zero. A direct Pod-IP
connection to port 8081 must fail. The cluster did not enforce NetworkPolicy in
our same-node allowed/denied test, so policy objects are not the security boundary.
Do not configure a public CDN/direct
OSS action URL for private files; all object traffic must pass the auth proxy.

## Tests and images

```sh
go -C auth test -race ./...
go -C auth vet ./...
go -C auth mod verify
docker build -f auth/Dockerfile -t rudolfs-auth:local auth
```

The tests exercise real RSA-signed OIDC tokens/JWKS, PKCE exchange, state binding,
replay, account restrictions, session expiry, CSRF, ownership isolation, HTML
escaping, one-time Token display, restart persistence, expiry/revocation and
streaming file authentication. An optional real Git test uses a local bare Git
repository, synthetic 1/8 MiB files and a local mock SSO provider:

```sh
RUDOLFS_TEST_UPSTREAM=http://127.0.0.1:18089 \
  go -C auth test -race -run '^TestGitLFSSmoke$' -v ./internal/login
```

Git and `git-lfs` must be on PATH. The test performs push, fresh clone, SHA-256
verification and credential revocation. It never uses GitHub credentials.
`Dockerfile.prebuilt` supports a minimal scratch image from a CGO-disabled Linux
binary and a trusted CA bundle when build-base registry access is unavailable.

## Kubernetes deployment order

1. Production uses the administrator-provisioned **`rudolfs-prod/rudolfs-data`**
   PVC: 1 GiB ESSD PL0, `ReadWriteOnce`, `alicloud-disk-essd-pl0`, already Bound.
   It mounts only in `rudolfs-auth` at `/data` for the Token database; large files
   remain in OSS. Do not recreate or resize the PVC during application updates.
   `deploy/token-pvc.yaml` is an example for separate environments; use their
   administrator-approved class and capacity.
2. Provision `rudolfs-oidc` from private files if not already present:

   ```sh
   kubectl --kubeconfig /path/to/config -n rudolfs-prod create secret generic rudolfs-oidc \
     --from-file=client-id=.secrets/oidc/client-id \
     --from-file=client-secret=.secrets/oidc/client-secret
   ```

3. Build/push the auth image and pin the digest in `deploy/k8s-auth.yaml`.
   Verify the existing PVC and apply the auth workload; wait for readiness. New volumes using
   WaitForFirstConsumer bind only after the consuming pod is scheduled.
4. Apply `deploy/lfs-ingress.json` to send the existing root/LFS ingress to the auth
   service. This change is essential: adding only `/tokens` leaves the LFS API open.
   The existing TLS secret and large-file upload timeout/buffering settings remain.
5. The storage container is included in `rudolfs-auth`, with a separate ephemeral
   cache and OSS-credential mount. The Token PVC and OIDC credential mount belong
   only to the gateway container. Gateway readiness checks the loopback backend.
   After the two-container Pod is ready, retire the old unprotected backend:

   ```sh
   kubectl --kubeconfig /path/to/config -n rudolfs-prod patch deployment rudolfs \
     --type=merge --patch-file auth/deploy/retire-standalone-backend.json
   ```

   `deploy/k8s/deployment.yaml` also keeps this legacy deployment at zero replicas
   to prevent a later base apply from reintroducing it. The old ClusterIP has no
   endpoints. NetworkPolicy alone was experimentally ineffective in this cluster;
   `backend-network-policy.yaml` is optional additional defense, not the boundary.
   Cluster administrators with pod/exec privileges remain trusted operators.
6. Verify all anonymous batch/object/verify requests return 401 and a Basic Auth
   challenge; the gateway readiness endpoint is healthy while Pod-IP:8081 is
   unreachable. Test a real member's Token with push/clone, revoke and confirm denial.

Do not apply the new workload before persistent storage is available. It replaces
the login-only deployment and requires that volume. Do not point the LFS ingress
at it until readiness succeeds. The old standalone Rust deployment must remain disabled.

## Browser form regression

Native Chromium form submissions are tested with an isolated local HTTPS server
and mock SSO login. Set the path to an installed Playwright module (with its
Chromium binary available); no production cookies or credentials are used:

```sh
RUDOLFS_TEST_PLAYWRIGHT=/absolute/path/to/playwright/index.mjs \
  go -C auth test -race -run 'TestBrowserTokenForms|TestPortalPolicy' -v ./internal/login
```

The browser creates a Token, verifies one-time display, revokes it and logs out.
The regular Go suite always checks the policy contract and rejects unsafe origins,
even when the optional browser test is not enabled.
