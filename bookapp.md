# Bookapp plan: restore service, then security hardening (Phase A, Phase 0, Phase 1)

Repo: `Binary-ShadowMonarch/Bookapp` (Go backend, SvelteKit frontend, Postgres, nginx, Docker Compose).
Scope: **first** bring production back and move CD off the self-hosted runner (Phase A), **then** stop leaking secrets (Phase 0) and harden authentication (Phase 1). Nothing else.

**Phase A has priority over everything below.** Do not start Phase 0 or Phase 1 merges until Phase A.5 has passed.

## How to use this file

- Do the tasks **in order**. Each task is one branch (`sec/<task-id>`) and one or more small commits.
- After every task run the task's **Verify** block and paste the output summary (not secrets) into your report.
- Tasks marked **[HUMAN]** are for the repo owner. Do not attempt them. Print the commands and stop.
- If the code differs from what this plan assumes (line numbers drift), trust the code, re-grep, and note the difference.

## Ground rules (read before touching anything)

1. **Never print, copy, or commit secret values.** This repo contains old passwords and JWTs in `backend/testall.sh`, `backend/checker.sh`, `backend/cookies.txt`, `backend/jar.txt`. Refer to them by file and line only, never in commit messages, PR text, logs or this report.
2. **Never run** `git filter-repo`, `git push --force`, or anything against production or the production host. The agent edits repo files only. Host setup, GitHub secrets, DNS, and triggering the first deploy are **[HUMAN]** steps. All checks run locally or in unit tests.
3. No drive-by refactors. Run `gofmt` only on files you edit. Keep each diff reviewable.
4. Do not change user-visible error strings the frontend matches on (see "Facts" below).
5. Do not add new dependencies unless a task says so. Prefer the standard library (`crypto/rand`, `crypto/sha256`, `crypto/subtle`).
6. After each task: `cd backend && gofmt -l ./internal ./cmd && go build ./... && go vet ./... && go test ./...` must pass.
7. If the dev stack cannot run (it needs Resend, SeaweedFS and Google values), rely on unit tests and mark manual steps `[HUMAN-VERIFY]` instead of faking them.

## Facts the plan relies on (verified in the repo)

- Go 1.24, `github.com/golang-jwt/jwt/v4 v4.5.2`, `golang.org/x/crypto` bcrypt, `lib/pq`. There are currently **zero** Go tests.
- `auth.Service` talks to Postgres through the `UserStore` interface (`backend/internal/auth/service.go`). Tests can build `&Service{store: fake}` directly, because `NewService` calls `log.Fatal` without env vars.
- `CreateToken(email, ttl)` and `ParseToken(token)` live in `backend/internal/auth/jwt.go`. Access and refresh tokens have identical claims, and `Authorize()` accepts either.
- `refresh_tokens.token` stores the **raw** JWT. Rotation does save-new then delete-old (not atomic).
- Verification code uses `math/rand` (`service.go` ~line 156). `/register/verify` has no attempt limit. `SaveVerification` upsert already resets `created_at = now()`.
- Frontend matches exact backend strings: `Login.svelte` ("invalid credentials", "user not found", `ACCOUNT ASSOCIATED WITH THIS EMAIL EXISTS SIGN IN USING GOOGLE`) and `Signup.svelte` (`...USING GOOGLE` / `...USING PASSWORD`). **Do not change the `ACCOUNT ASSOCIATED...` strings.**
- Frontend refreshes via `POST /api/refresh` from the browser (`Login.svelte`, `library/+page.svelte`). Two tabs can refresh at the same time.
- **Signup/verify do NOT go through nginx `/api`.** SvelteKit server actions call `http://backend:8080/api/register/request` and `/api/register/verify` directly, so the backend sees only the frontend container's IP and nginx's `/api` rate limits never apply to that path. Consequence: the per-email attempt counter in T1.3 is the real brute-force defence, and T1.4 also rate-limits the SvelteKit routes.
- Only the `deploy` job in `.github/workflows/cd.yml` used the self-hosted runner (label `bookapp-prod`); CI and the image build already use `ubuntu-latest`. The runner host was also the production host (`docker compose up -d` ran locally on it).
- CI triggers on `pull_request` and `push`; CD triggers on `workflow_run` of CI filtered only by branch name, so a fork PR from a branch named `master` can currently reach CD (fixed in A.3).
- Production domain is `books.saurabp.com.np` (CORS list, compose `ORIGIN`, and the nginx host check all use it). TLS was terminated outside the stack (CloudPanel behind Cloudflare), and nginx in the stack serves plain HTTP on host port `4353`.
- nginx is bind-mounted (`./nginx/nginx.conf`), published on host port `4353`. Its `login` zone regex `^/api/(login|signup|auth)` does not match `/api/register/*` or `/api/refresh`.
- No migration tool. `db-init/init.sql` only runs on an empty volume, so prod needs hand-applied SQL.

## Task map

| ID | Task | Depends on |
|----|------|-----------|
| A.0 | **[HUMAN]** Check the VPS, tear down the old stack | none |
| A.1 | **[HUMAN]** Prepare the VPS (deploy user, SSH key, .env) | A.0 |
| A.2 | **[HUMAN]** GitHub environment, secrets and variables | A.1 |
| A.3 | Rewrite `cd.yml` (GitHub-hosted deploy over SSH, fork guard) | none |
| A.4 | `scripts/remote-deploy.sh`, README, legacy note | A.3 |
| A.5 | **[HUMAN]** First deploy, verify, then remove the runner | A.0 to A.4 |
| T0.1 | Stop logging tokens/state | A.5 |
| T0.2 | Remove tracked binaries and cookie files | none |
| T0.3 | Remove hardcoded credentials from scripts | none |
| T0.4 | **[HUMAN]** Rotate secrets, purge history | T0.1 to T0.3 merged |
| T1.1 | Token `typ` claim, algorithm pinning, first tests, CI test step | T0.1 |
| T1.2 | Hashed refresh tokens, atomic rotation, reuse detection | T1.1 |
| T1.3 | Verification codes: `crypto/rand`, attempt cap, resend cooldown | none (DB migration shared with T1.2) |
| T1.4 | nginx rate-limit fix | none |
| T1.5 | Login error uniformity, bcrypt cost, password cap, Google `email_verified` | T1.1 |

---

## Phase A: move CD off the self-hosted runner and deploy to the existing VPS (DO THIS FIRST)

**Goal:** GitHub does all CI/CD on its own hosted runners (`ubuntu-latest`). The VPS only runs the containers: it never builds anything and never runs a runner. The self-hosted runner is removed.

**Why first:** the runner is the only thing that deploys today. The old `deploy` job ran `docker compose up -d` on the runner itself, so the runner and the VPS are the same machine. A self-hosted runner on a public repo is also a standing risk. The new deploy path has to exist before the runner goes.

**How it works:**

```
push to master -> CI (ubuntu-latest) -> CD prepare -> build+push to GHCR (ubuntu-latest)
                                                   -> deploy (ubuntu-latest) --SSH--> VPS: compose pull && up -d --no-build
```

The image build already runs on `ubuntu-latest` and pushes multi-arch images to GHCR. The deploy job connects to the VPS over SSH, copies the compose files and nginx config, pulls the images, starts the stack and smoke-tests it. `docker-compose.prod.yml` sets `image:` for frontend and backend and the deploy uses `--no-build`, so nothing is ever built on the VPS. (The `build:` keys in `docker-compose.yml` are for local development only.)

**Order:** you do A.0 and A.1 while the agent does A.3 and A.4, then A.2, then A.5. Phases 0 and 1 wait until A.5 passes.

### A.0 [HUMAN] Check the VPS and clear the old stack

1. Confirm Docker and the compose plugin work: `docker --version && docker compose version`. See what is there: `docker ps -a`, `docker compose ls`, and where the runner lives: `systemctl list-units 'actions.runner*'`.
2. The old data is not needed, so bring the old stack down **with its volumes**, from the old runner workspace directory: `docker compose -f docker-compose.yml -f docker-compose.prod.yml down -v` (if compose complains about unset variables, set `GHCR_OWNER` and `IMAGE_TAG` to any value). This matters: the compose files fix container names (`bookapp-proxy`, `bookapp-db`, and so on) and host port 4353, so the new deploy would hit name and port conflicts otherwise. A leftover `pgdata` volume would also keep the old Postgres password and ignore the new `POSTGRES_PASSWORD`.
3. Confirm the outer front door (CloudPanel and Cloudflare) still forwards to `localhost:4353` with the `Host` header preserved. nginx returns 444 unless the host is `books.saurabp.com.np` or `localhost`.
4. Leave the runner service alone for now. It is removed in A.5, after the new deploy works.

### A.1 [HUMAN] Prepare the VPS (one time)

1. Create user `deploy` (no password, no sudo) and add it to the `docker` group. Note that this is root-equivalent, so protect the key. `mkdir /opt/bookapp && chown deploy: /opt/bookapp`. Keep the directory name `bookapp` so compose volume names stay `bookapp_*`.
2. `sshd`: key-only login, `PermitRootLogin no`, `PasswordAuthentication no`. Install `fail2ban`. Port 22 must be reachable from the internet, because GitHub runner IPs change.
3. On your own machine: `ssh-keygen -t ed25519 -f bookapp_deploy -N ""`. Put the **public** key in `/home/deploy/.ssh/authorized_keys` prefixed with `restrict ` (blocks forwarding and pty). The private key goes only into the GitHub secret.
4. Get the host key from a trusted network and verify its fingerprint against the provider console: `ssh-keyscan -p <port> <host>`. That output becomes the `DEPLOY_KNOWN_HOSTS` secret.
5. Create `/opt/bookapp/.env` with mode `600` from `.env_template`. Needed: `COMPOSE_PROJECT_NAME=bookapp`, `JWT_SECRET` (new: `openssl rand -hex 32`), `POSTGRES_USER`, `POSTGRES_DB`, `POSTGRES_PASSWORD` (new), `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URL` (must match Google Cloud Console), `SEAWEEDFS_FILER_URL=http://seaweedfs-filer:8888`, `SEAWEEDFS_BASE_PATH`, `RESEND_API_KEY`, `RESEND_EMAIL`, `COOKIE_SECURE`. The old data is gone, so fresh secrets are fine and double as the rotation in T0.4.

### A.2 [HUMAN] GitHub settings

1. Settings > Environments > new environment `production` (just a label, even though this is a dev deployment). Deployment branches: **selected branches, `master` only**. Add secrets: `DEPLOY_HOST`, `DEPLOY_USER` (`deploy`), `DEPLOY_SSH_KEY` (private key contents), `DEPLOY_KNOWN_HOSTS`. Add variables: `DEPLOY_PATH` (`/opt/bookapp`), `DEPLOY_PORT` (only if not 22), `BOOKAPP_SMOKE_URL` (`https://books.saurabp.com.np/`), `BOOKAPP_API_SMOKE_URL` (`https://books.saurabp.com.np/api/healthz`).
2. Delete the repository variable `BOOKAPP_ENV_FILE`, and make sure no secret with the same names exists at repository level.
3. Settings > Actions > General: fork PR workflows require approval for all outside collaborators; default workflow permissions read-only.
4. Optional: set the `bookapp-frontend` and `bookapp-backend` GHCR packages to public (the source is public and no secrets are baked in). The deploy works either way because it logs in with the job token.

### A.3 Rewrite `.github/workflows/cd.yml`

Do these in one commit. Keep the build job, the pinned action SHAs and the rollback mode as they are.

1. **Fork guard (critical).** CI runs on `pull_request`, and CD triggers on `workflow_run` filtered by branch name. A fork PR from a branch named `master` would pass that filter, and CD would build the fork's code, push it as `:latest`, and deploy it with production secrets. Change the `prepare` job `if` to:
   ```yaml
   if: >
     github.event_name == 'workflow_dispatch' ||
     (github.event_name == 'workflow_run' &&
      github.event.workflow_run.conclusion == 'success' &&
      github.event.workflow_run.event == 'push' &&
      github.event.workflow_run.head_repository.full_name == github.repository)
   ```
2. In `prepare`, stop interpolating `${{ inputs.* }}` and `${{ github.event.* }}` directly into the shell script. Pass them through a step `env:` (`INPUT_MODE`, `INPUT_ROLLBACK_TAG`, `EVENT_NAME`, `HEAD_SHA`) and read them as shell variables.
3. Workflow-level `concurrency`: set `cancel-in-progress: false` so a newer push never kills a deploy half-way. Do not add a job-level `concurrency` with the same group.
4. Replace the whole `deploy` job with:
   ```yaml
     deploy:
       name: Deploy to Production
       if: github.repository == 'Binary-ShadowMonarch/bookapp'
       needs:
         - prepare
         - build-and-push
       runs-on: ubuntu-latest
       timeout-minutes: 20
       environment:
         name: production
         url: ${{ vars.BOOKAPP_SMOKE_URL }}
       permissions:
         contents: read
         packages: read
       env:
         DEPLOY_HOST: ${{ secrets.DEPLOY_HOST }}
         DEPLOY_USER: ${{ secrets.DEPLOY_USER }}
         DEPLOY_PORT: ${{ vars.DEPLOY_PORT || '22' }}
         DEPLOY_PATH: ${{ vars.DEPLOY_PATH }}
         GHCR_OWNER: ${{ needs.prepare.outputs.ghcr_owner }}
         IMAGE_TAG: ${{ needs.prepare.outputs.image_tag }}
         DEPLOY_MODE: ${{ needs.prepare.outputs.mode }}
       steps:
         - name: Checkout code
           uses: actions/checkout@34e114876b0b11c390a56381ad16ebd13914f8d5
           with:
             ref: ${{ needs.prepare.outputs.source_ref }}
             persist-credentials: false

         - name: Validate deploy configuration
           run: |
             set -euo pipefail
             for v in DEPLOY_HOST DEPLOY_USER DEPLOY_PATH; do
               [ -n "${!v}" ] || { echo "$v is not configured (see Phase A.2)" >&2; exit 1; }
             done
             [[ "$DEPLOY_PATH" =~ ^/[A-Za-z0-9._/-]+$ ]] || { echo "DEPLOY_PATH must be an absolute path" >&2; exit 1; }
             [[ "$DEPLOY_PORT" =~ ^[0-9]+$ ]] || { echo "DEPLOY_PORT must be numeric" >&2; exit 1; }

         - name: Configure SSH
           env:
             SSH_KEY: ${{ secrets.DEPLOY_SSH_KEY }}
             KNOWN_HOSTS: ${{ secrets.DEPLOY_KNOWN_HOSTS }}
           run: |
             set -euo pipefail
             umask 077
             mkdir -p ~/.ssh
             printf '%s\n' "$SSH_KEY" > ~/.ssh/deploy_key
             printf '%s\n' "$KNOWN_HOSTS" > ~/.ssh/known_hosts
             {
               echo "Host prod"
               echo "  HostName $DEPLOY_HOST"
               echo "  User $DEPLOY_USER"
               echo "  Port $DEPLOY_PORT"
               echo "  IdentityFile ~/.ssh/deploy_key"
               echo "  IdentitiesOnly yes"
               echo "  StrictHostKeyChecking yes"
               echo "  UserKnownHostsFile ~/.ssh/known_hosts"
             } > ~/.ssh/config

         - name: Upload deployment files
           run: |
             set -euo pipefail
             tar czf - docker-compose.yml docker-compose.prod.yml nginx db-init scripts/remote-deploy.sh \
               | ssh prod "mkdir -p '$DEPLOY_PATH' && tar xzf - -C '$DEPLOY_PATH' && chmod 750 '$DEPLOY_PATH/scripts/remote-deploy.sh'"

         - name: Deploy
           env:
             GHCR_TOKEN: ${{ secrets.GITHUB_TOKEN }}
             GHCR_ACTOR: ${{ github.repository_owner }}
           run: |
             set -euo pipefail
             printf '%s' "$GHCR_TOKEN" | ssh prod \
               "cd '$DEPLOY_PATH' && GHCR_OWNER='$GHCR_OWNER' IMAGE_TAG='$IMAGE_TAG' GHCR_ACTOR='$GHCR_ACTOR' ./scripts/remote-deploy.sh"

         - name: Public smoke check
           if: ${{ vars.BOOKAPP_API_SMOKE_URL != '' }}
           env:
             SITE_URL: ${{ vars.BOOKAPP_SMOKE_URL }}
             API_URL: ${{ vars.BOOKAPP_API_SMOKE_URL }}
           run: |
             set -euo pipefail
             for url in "$SITE_URL" "$API_URL"; do
               [ -n "$url" ] || continue
               ok=0
               for attempt in $(seq 1 20); do
                 if curl --fail --silent --show-error --connect-timeout 5 --max-time 10 "$url" > /dev/null; then ok=1; break; fi
                 echo "attempt $attempt/20 failed for $url, retrying in 5s..."; sleep 5
               done
               [ "$ok" = 1 ] || { echo "public smoke check failed: $url" >&2; exit 1; }
             done

         - name: Diagnostics on failure (status only, never logs)
           if: failure()
           run: |
             ssh prod "cd '$DEPLOY_PATH' && GHCR_OWNER='$GHCR_OWNER' IMAGE_TAG='$IMAGE_TAG' docker compose --env-file .env -f docker-compose.yml -f docker-compose.prod.yml ps" || true

         - name: Deployment summary
           run: |
             {
               echo "## Deployment completed"
               echo "- Mode: $DEPLOY_MODE"
               echo "- Tag: $IMAGE_TAG"
             } >> "$GITHUB_STEP_SUMMARY"
   ```
   The old step that printed nginx, frontend and backend logs is gone on purpose: Actions logs are public and backend logs currently contain tokens (fixed in T0.1). Read logs over SSH instead.
5. Confirm `grep -n "self-hosted\|bookapp-prod\|BOOKAPP_ENV_FILE" -r .github README.md` finds nothing afterwards, except README text you rewrite in A.4.

### A.4 Add `scripts/remote-deploy.sh` and update the README

1. Create `scripts/remote-deploy.sh` (executable, `#!/usr/bin/env bash`). It runs **on the host**, reads the GHCR token from stdin, and logs out on exit:
   ```bash
   #!/usr/bin/env bash
   # Runs ON the production host, called over SSH by .github/workflows/cd.yml.
   set -euo pipefail
   cd "$(dirname "$0")/.."

   : "${GHCR_OWNER:?}" "${IMAGE_TAG:?}" "${GHCR_ACTOR:?}"
   [[ "$GHCR_OWNER" =~ ^[a-z0-9-]+$ ]]      || { echo "bad GHCR_OWNER" >&2; exit 1; }
   [[ "$IMAGE_TAG"  =~ ^[A-Za-z0-9._-]+$ ]] || { echo "bad IMAGE_TAG" >&2; exit 1; }
   [ -f .env ] || { echo "missing $(pwd)/.env (see plan A.1)" >&2; exit 1; }

   export GHCR_OWNER IMAGE_TAG
   dc() { docker compose --env-file .env -f docker-compose.yml -f docker-compose.prod.yml "$@"; }

   trap 'docker logout ghcr.io >/dev/null 2>&1 || true' EXIT
   docker login ghcr.io -u "$GHCR_ACTOR" --password-stdin >/dev/null

   dc pull frontend backend
   dc up -d --no-build --remove-orphans

   # nginx.conf is bind-mounted: validate, then reload so config changes apply without a restart
   dc exec -T nginx nginx -t
   dc exec -T nginx nginx -s reload

   for entry in "frontend|http://localhost:4353/" "backend|http://localhost:4353/api/healthz"; do
     name="${entry%%|*}"; url="${entry#*|}"; ok=0
     for attempt in $(seq 1 20); do
       if curl --fail --silent --show-error --connect-timeout 5 --max-time 10 -H "Host: localhost" "$url" >/dev/null; then ok=1; break; fi
       echo "$name smoke attempt $attempt/20 failed, retrying in 3s..."; sleep 3
     done
     [ "$ok" = 1 ] || { echo "$name smoke check failed: $url" >&2; dc ps; exit 1; }
   done

   dc ps
   docker image prune -f >/dev/null
   ```
2. `shellcheck scripts/remote-deploy.sh` is clean (install it locally or in CI if needed). Do not run the script locally.
3. README "Deployment" and "CI/CD" sections (around lines 219 to 280): replace the self-hosted-runner instructions with the new flow (GitHub-hosted runners, `production` environment, secrets and variables from A.2, SSH push, rollback via `workflow_dispatch` with `deploy_mode=rollback`). Do not put the host IP, username or paths other than `/opt/bookapp` in the README. Remove the sentence about `clean: false` on the persistent workspace.
4. Add `# LEGACY: manual deploy for the old server, not used by CD` as the first comment of `deploy.sh`. Do not delete it.

### A.5 [HUMAN] First deploy, verification, then remove the runner

1. Merge the Phase A branch to `master`. CI runs, then CD deploys automatically. (Manual runs: Actions > CD > Run workflow, which only works once the workflow file is on `master`.) Watch the run under the `production` environment.
2. If it fails, fix the cause and re-run. Typical first-run problems: wrong `known_hosts` entry, `.env` missing a variable, `deploy` user not in the `docker` group, old `bookapp-*` containers still present (A.0 step 2), port 4353 blocked by a firewall.
3. Check: the Actions run is green (VPS-local and public smoke checks both passed), `https://books.saurabp.com.np` loads, log in, upload a test book and open it. On the VPS, `docker images` should show only pulled `ghcr.io/...` images and nothing built locally.
4. **Now remove the runner.** In GitHub: Settings > Actions > Runners > `bookapp-prod` > Remove (it shows a removal token). On the VPS, in the runner directory: `sudo ./svc.sh stop && sudo ./svc.sh uninstall && ./config.sh remove --token <TOKEN>`. Then delete the runner directory (including `_work`), remove the runner's dedicated user and its `docker` group membership if it had one, and revoke any personal access token used for it.
5. **Do not merge Phase 1 branches until A.5 passes**, and read the rollout notes below: every merge to `master` now deploys automatically.

---

## Phase 0: stop the bleeding

### T0.1 Stop logging secrets

**Why:** `Refresh()` logs the old refresh token and both new tokens. The CD "diagnostics on failure" step prints backend logs into GitHub Actions output, which is public for a public repo.

**Steps**
1. `backend/internal/auth/service.go`, inside `Refresh()`: delete the log lines that print `oldRefreshToken`, `newAccessToken`/`newRefreshToken`, and the `"DEBUG:refresh token deleted  : %s", err` line (it also prints a nil error).
2. `backend/internal/handlers/google.go`: remove the log lines that print the OAuth `state` value (the generated one and the cookie-vs-URL comparison). Keep logging that validation failed, without values.
3. Sweep: `grep -rn -E 'log\.(Print|Printf|Println).*([Tt]oken|[Pp]assword|state|code|secret)' backend --include=*.go`. For every hit, make sure no token, password, state, verification-code or secret **value** is interpolated. Leave email logging alone (handled later by structured logging).

**Verify**
- Standard build/vet/test (rule 6).
- The sweep grep shows only lines that log events without values.

**Commit:** `fix(auth): stop logging tokens and oauth state`

### T0.2 Remove tracked binaries and cookie files

**Steps**
1. `git rm backend/main backend/tmp/main backend/tmp/build-errors.log backend/cookies.txt backend/jar.txt`
2. Append to `.gitignore`: `backend/main`, `backend/tmp/`, `cookies.txt`, `jar.txt`, `*.cookiejar`.
3. `.github/workflows/ci.yml` (backend job): change `go build ./cmd/server/main.go` to `go build -o /dev/null ./cmd/server`. The old command writes a `main` binary into `backend/`, which is how it ended up committed.

**Verify:** `git ls-files | grep -E '^backend/(main|tmp/|cookies|jar)'` prints nothing. `git status` is clean after `go build -o /dev/null ./cmd/server`.

**Commit:** `chore: drop committed binaries and cookie jars, ignore them`

### T0.3 Remove hardcoded credentials from scripts

**Steps**
1. `backend/testall.sh`: replace the hardcoded `PGPASSWORD` assignment with `: "${PGPASSWORD:?set PGPASSWORD in your environment}"`.
2. `backend/checker.sh`: replace hardcoded `EMAIL` and `PASSWORD` with `EMAIL="${TEST_EMAIL:?}"` and `PASSWORD="${TEST_PASSWORD:?}"`. Default `COOKIEJAR` to `$(mktemp)`.
3. Check `backend/test.sh` and `backend/mailtest.sh` the same way.
4. Whole-tree scan, reviewing hits manually: `grep -rIn -E "(password|passwd|secret|api_key|token)[A-Za-z_]*\s*[=:]\s*['\"][^'\"]{6,}" --exclude-dir=.git --exclude-dir=node_modules .` Placeholders in `.env_template` are fine.
5. Add a one-line header to each script: `# NOTE: endpoints may be stale (missing /api prefix)`. Do not rewrite them.

**Verify:** the scan finds no real credential. `bash -n` passes on every edited script.

**Commit:** `chore(scripts): read credentials from environment`

### T0.4 [HUMAN] Rotate and purge

Agent: print this section to the owner and stop.

1. **Rotate first** (this is what actually fixes the leak): the Postgres password if the old script value was ever used, the test account's password (and anywhere else it is reused), and `JWT_SECRET`. Rotating `JWT_SECRET` logs everyone out, which T1.1/T1.2 do anyway.
2. **Purge history:** run in a fresh clone, using a replace-text file the owner writes locally (never pasted into chat or PRs):
   ```
   git filter-repo --invert-paths --path backend/main --path backend/tmp --path backend/cookies.txt --path backend/jar.txt
   git filter-repo --replace-text ../replace.txt
   ```
   Then force-push. Old clones, forks and GitHub's cached commit views keep the data, so rotation is the real fix and the purge is hygiene.
3. Re-clone afterwards. `.git` should drop well below the current ~89 MB.

---

## Phase 1: authentication hardening

### Shared DB migration (used by T1.2 and T1.3)

Create `db-migrations/001_auth_hardening.sql`. It must be **additive and idempotent**, so a rollback to the old binary still works:

```sql
BEGIN;
ALTER TABLE public.refresh_tokens ADD COLUMN IF NOT EXISTS used_at TIMESTAMPTZ;
COMMENT ON COLUMN public.refresh_tokens.token IS 'SHA-256 hex digest of the refresh JWT, never the raw token';
ALTER TABLE public.email_verifications ADD COLUMN IF NOT EXISTS attempts INTEGER NOT NULL DEFAULT 0;
COMMIT;
```

Mirror both columns in the `CREATE TABLE` statements in `db-init/init.sql` for fresh installs. Do **not** rename `token`.

### T1.1 Token `typ` claim and algorithm pinning

**Why:** a stolen refresh token currently works as a Bearer access token for 7 days, even after logout. Parsing does not pin the algorithm or require `exp`.

**Steps** (`backend/internal/auth/jwt.go`, `service.go`)
1. Add constants `TokenTypeAccess = "access"`, `TokenTypeRefresh = "refresh"`. Add `Type string \`json:"typ"\`` to `Claims`.
2. Change signatures to `CreateToken(email, tokenType string, ttl time.Duration)` and `ParseToken(tokenStr, wantType string) (*Claims, error)`.
3. In `ParseToken`: use `jwt.NewParser(jwt.WithValidMethods([]string{"HS256"}))`. After parsing, reject if `claims.Type != wantType`, `claims.Email == ""`, or `claims.ExpiresAt == nil` (a token without `exp` would never expire).
4. Update callers: `issueAndSaveTokens` and `Refresh` pass the right type. `Authorize()` calls `ParseToken(token, TokenTypeAccess)`. `Refresh` calls `ParseToken(old, TokenTypeRefresh)`. Ignore the commented-out legacy blocks.
5. Fix the `log.Fatal` message in `getJwtSecret` to say `JWT_SECRET`.
6. Add `backend/internal/auth/jwt_test.go` (table-driven, `t.Setenv("JWT_SECRET", "test-secret-test-secret-test-secret")`). Cases: access accepted as access, refresh rejected as access, access rejected as refresh, expired rejected, wrong secret rejected, HS512-signed rejected, `alg=none` (`jwt.UnsafeAllowNoneSignatureType`) rejected, missing `typ` rejected, missing `exp` rejected.
7. `.github/workflows/ci.yml`, backend job: add a step `go test -race ./...` after Vet.

**Verify:** standard checks plus `go test -race ./internal/auth/...` is green.
**Note for owner:** tokens issued before this change have no `typ`, so everyone logs in again once.

**Commit:** `feat(auth): typed tokens, pinned HS256, require exp; add first tests`

### T1.2 Hashed refresh tokens, atomic rotation, reuse detection

**Design**
- Store `hex(sha256(rawToken))` in the existing `token` column. The raw JWT is never stored.
- Rotation is a single transaction: mark the old row used (`UPDATE ... WHERE used_at IS NULL AND expires_at > now() RETURNING user_id`), then insert the new row. Two parallel refreshes cannot both succeed.
- A used token seen again **after a 10 s grace window** means theft or replay: delete all of that user's refresh tokens. Inside the grace window (two tabs refreshing at once), return 401 without revoking.

**Steps**
1. `UserStore` interface (`service.go`): rename params to `tokenHash`. Remove `FindRefreshToken`. Add:
   ```go
   RotateRefreshToken(oldHash, newHash string, newExpiresAt time.Time) (userID int, err error) // ErrRefreshTokenInvalid if no live row
   GetRefreshTokenState(tokenHash string) (userID int, usedAt *time.Time, err error)         // ErrRefreshTokenNotFound if absent
   ```
   Define both errors in `store/postgres.go`. Keep `DeleteAllRefreshTokensForUser`.
2. `store/postgres.go`: implement the two methods (`BeginTx`, `UPDATE ... RETURNING user_id`, `sql.ErrNoRows` becomes `ErrRefreshTokenInvalid`, then `INSERT`, `Commit`, deferred `Rollback`).
3. `auth` package: add `hashToken(raw string) string` (sha256 + hex) and `const reuseGrace = 10 * time.Second`.
4. Rewrite `Refresh(old)`:
   1. `claims, err := ParseToken(old, TokenTypeRefresh)`. On error return `ErrUnauthorized`.
   2. Create new access and refresh tokens from `claims.Email`.
   3. `uid, err := s.store.RotateRefreshToken(hashToken(old), hashToken(newRefresh), time.Now().UTC().Add(RefreshTTL))`.
   4. On `ErrRefreshTokenInvalid`: call `GetRefreshTokenState(hashToken(old))`. If found, `usedAt != nil` and `time.Since(*usedAt) > reuseGrace`: call `DeleteAllRefreshTokensForUser(userID)` and log `SECURITY: refresh token reuse detected for user <id>; all sessions revoked` (no token in the log). Always return `ErrUnauthorized`.
   5. Return the new pair. Do not call `FindByID` (one fewer DB query).
5. `issueAndSaveTokens` saves `hashToken(refreshToken)`. `LogoutWithTokenRevocation` deletes `hashToken(refreshToken)`.
6. Tests in `auth` using a `fakeStore` that embeds `UserStore` and overrides only the refresh methods (map plus mutex): rotation works and returns new tokens; the old token is rejected afterwards; replay inside the grace window returns 401 and keeps the user's other sessions; replay after the grace window (set `usedAt` in the past) returns 401 and wipes the user's sessions; access token passed to `Refresh` is rejected; the stored value never equals the raw token.

**Verify**
- Standard checks plus the new tests.
- `[HUMAN-VERIFY]` against the dev stack after applying the migration: log in, `POST /api/refresh` with the cookie jar (succeeds), replay the **old** refresh cookie after 11 s (401), then try the **new** cookie (401, because sessions were revoked).
- `[HUMAN-VERIFY]` `SELECT token FROM refresh_tokens LIMIT 1;` shows a 64-char hex string, not a JWT.

**Commit:** `feat(auth): hash refresh tokens, atomic rotation, reuse detection`

### T1.3 Verification codes: CSPRNG, attempt cap, resend cooldown

**Steps**
1. `service.go`: extract `newVerificationCode() (string, error)` using `crypto/rand` (`rand.Int(rand.Reader, big.NewInt(1_000_000))`, format `%06d`). Remove the `math/rand` import (the only use is the code line; confirm with grep).
2. **Cooldown.** In `store.SaveVerification`, make the upsert conditional and reset attempts:
   ```sql
   ... ON CONFLICT (email) DO UPDATE
       SET hashed_password = excluded.hashed_password, code = excluded.code,
           expires_at = excluded.expires_at, created_at = now(), attempts = 0
       WHERE email_verifications.created_at < now() - interval '60 seconds'
   ```
   If `RowsAffected() == 0`, return `ErrVerificationTooSoon`.
3. **Attempt cap.** Replace `GetVerification` with `ConsumeVerificationAttempt(email string, max int) (hashedPw, code string, err error)`:
   ```sql
   UPDATE email_verifications SET attempts = attempts + 1
   WHERE email = $1 AND expires_at > now() AND attempts < $2
   RETURNING hashed_password, code
   ```
   Zero rows: run `SELECT attempts FROM email_verifications WHERE email=$1 AND expires_at>now()`. If the row exists and `attempts >= max`, return `ErrTooManyAttempts`, otherwise `ErrVerificationNotFound`. Use `const maxVerifyAttempts = 5`.
4. `VerifyCode`: call the new store method, then compare `code` with `subtle.ConstantTimeCompare`. A mismatch returns `ErrUnauthorized`. On success create the user and delete the verification row, as now. Also fix the existing `u, _ := s.store.FindByEmail(email)`: handle the error instead of dereferencing a possibly-nil `u`.
5. Handlers: `request_verify.go` maps `ErrVerificationTooSoon` to **429** with `Retry-After: 60` and body `please wait before requesting another code`. `verify.go` maps `ErrTooManyAttempts` to **429** with `too many attempts, request a new code`, and everything else stays `401 invalid code`. Both existing frontend actions already display the backend body text.
6. Tests (fake store): code is 6 digits; 5 wrong guesses then the correct code returns `ErrTooManyAttempts`; the correct code on attempt 1 to 5 succeeds; a second `RequestVerification` within 60 s returns `ErrVerificationTooSoon`.

**Verify:** standard checks plus the new tests. `[HUMAN-VERIFY]` with a real DB: the SQL cooldown and attempt counter behave as above.

**Commit:** `feat(auth): CSPRNG verification codes, attempt cap, resend cooldown`

### T1.4 nginx rate-limit fix

**Steps** (`nginx/nginx.conf`)
1. Add near the existing zones:
   ```nginx
   map $request_method $post_only_key { default ""; POST $binary_remote_addr; }  # empty key is not counted
   limit_req_zone $post_only_key zone=auth_post:10m rate=10r/m;
   limit_req_zone $binary_remote_addr zone=session:10m rate=30r/m;
   limit_req_status 429;
   ```
2. Replace the old auth location with three blocks placed before `location /`. Copy the same `proxy_set_header` lines the neighbouring blocks use. The third block must also copy the `location /` block's `proxy_http_version` and WebSocket header lines.
   ```nginx
   # direct API auth endpoints
   location ~* ^/api/(login|register|auth)(/|$) { limit_req zone=login burst=3 nodelay; proxy_pass http://backend; ... }
   # session maintenance, more generous
   location ~* ^/api/(refresh|logout)$ { limit_req zone=session burst=10 nodelay; proxy_pass http://backend; ... }
   # SvelteKit form actions that call the backend server-side (bypass /api); only POSTs counted
   location ~* ^/(signup|login)(/|$) { limit_req zone=auth_post burst=3 nodelay; proxy_pass http://frontend; ... }
   ```
3. Do not touch the static-assets block, the `/api/` block, or the security headers.

**Verify**
- Syntax: `docker run --rm --add-host backend:127.0.0.1 --add-host frontend:127.0.0.1 -v "$PWD/nginx/nginx.conf:/etc/nginx/nginx.conf:ro" nginx:1.27-alpine nginx -t` (the `--add-host` flags avoid "host not found in upstream").
- `[HUMAN-VERIFY]` behaviour on the dev stack (host port 4353): `for i in $(seq 1 8); do curl -s -o /dev/null -w '%{http_code} ' -X POST localhost:4353/api/register/verify -d 'mail=a@b.co&code=000000'; done` shows about four passes (401), then **429**. Same for `POST /signup/verify`. 20 rapid `GET /signup` requests never return 429.

**Commit:** `fix(nginx): rate-limit the real auth routes, POST-only on signup pages`

### T1.5 Login uniformity, bcrypt cost, password cap, Google `email_verified`

**Steps**
1. **Uniform login errors** (`service.go` `Login`): unknown user and wrong password must both return `ErrInvalidCredentials` with the same HTTP 401 body `invalid credentials`. For the unknown-user path, run `CheckPassword` against a package-level dummy bcrypt hash (generated once with `sync.Once` at the current cost) so timing matches. Keep the `ACCOUNT ASSOCIATED WITH THIS EMAIL EXISTS SIGN IN USING <PROVIDER>` response as is (the frontend depends on it, and `/register/request` reveals the same fact). In `frontend/src/lib/Login.svelte`, delete the now-dead `'user not found'` branch (~lines 114 to 115).
2. **bcrypt cost 12** (`bcrypt.go`): `const BcryptCost = 12`. Add rehash-on-login: if `bcrypt.Cost([]byte(u.HashedPassword)) < BcryptCost` after a successful check, hash again and call `store.Update(u)`. Best-effort: log a failure without a value and never fail the login.
3. **Password cap:** in `RequestVerification`, reject `len([]byte(password)) > 72` with `password must be at most 72 bytes` (HTTP 400). Keep the existing minimum of 8. Add a test showing that over-72-byte input is rejected.
4. **Google `email_verified`** (`LoginOrRegisterWithGoogle`): read `payload.Claims["email_verified"]`. Accept bool `true` or string `"true"`, otherwise return an error before any lookup or user creation.
5. `handlers/google.go`: replace `http.Error(w, "failed to sign in with google: "+err.Error(), 500)` with a generic message and log the error server-side.
6. Tests: unknown user and wrong password produce errors that are `errors.Is(err, ErrInvalidCredentials)` with identical messages; a cost-10 hash is upgraded to cost 12 after login (assert via `bcrypt.Cost` on the value passed to `Update`); `email_verified=false` is rejected.

**Verify:** standard checks plus the new tests. `[HUMAN-VERIFY]` in the browser: bad password and unknown email show the same message; Google login still works.

**Commit:** `feat(auth): uniform login errors, bcrypt cost 12, 72-byte cap, require google email_verified`

---

## Rollout [HUMAN]

Order matters:

**Every merge to `master` now deploys automatically (Phase A), so order matters.**

1. Merge in task order. Confirm CI is green, including the new `go test -race`.
2. **Before merging T1.2 and T1.3** (that merge triggers a deploy), apply the migration to prod. It is additive, so the currently running version keeps working:
   `docker compose exec -T db psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" < db-migrations/001_auth_hardening.sql`
3. One-time purge of old plaintext tokens (everyone logs in again): `TRUNCATE public.refresh_tokens;`
4. Rotate `JWT_SECRET` in `$DEPLOY_PATH/.env` on the host (skip if you already generated fresh secrets in A.1).
5. Merge, and let the normal CD run deploy (or trigger it from Actions).
6. nginx is validated and reloaded automatically by `scripts/remote-deploy.sh` (Phase A.4), so no manual reload is needed.
7. Smoke: login, refresh, library, then the rate-limit curl loops from T1.4.
8. Rollback is safe: the migration only adds columns. An old binary will simply fail to match hashed tokens and users log in again.

## Out of scope (found during the scan, for later)

- The verify page's `resend` action calls `/api/signup/resend`, which does not exist, so resend is broken. A proper fix needs a backend route and a decision on how to re-request without the password.
- `/register/request` reveals whether an email is registered (the UI relies on it). A real fix is a UX decision.
- nginx listens on plain HTTP behind something that terminates TLS. If that is a tunnel or CDN, `$binary_remote_addr` may be the proxy's IP; check and add `real_ip` handling.
- Per-request double JWT parse plus a DB lookup, no tests beyond auth, structured logging, metrics, upload limits, backups: Phases 2 to 4.

## Definition of done

- [ ] The VPS is deployed by a GitHub-hosted-runner job over SSH (Phase A.5 passed), nothing is built on the VPS, the `bookapp-prod` runner is removed from GitHub and the VPS, and no `self-hosted` reference remains in the repo.
- [ ] The `production` environment is restricted to `master`, and CD refuses runs from fork PRs.
- [ ] No token, state, code or password value appears in any log line (T0.1 sweep clean).
- [ ] No tracked binaries or cookie files; no hardcoded credentials in the tree (T0.2, T0.3).
- [ ] Owner has rotated secrets and purged history (T0.4).
- [ ] Refresh token as Bearer is rejected; `alg=none`/HS512 tokens are rejected (T1.1 tests).
- [ ] Refresh tokens are stored hashed; replay after the grace window revokes all sessions (T1.2 tests).
- [ ] Verification codes are CSPRNG, capped at 5 attempts, 60 s resend cooldown (T1.3 tests).
- [ ] `/api/register/*`, `/api/refresh`, and POSTs to `/signup/*` are rate-limited and return 429 (T1.4).
- [ ] Login errors are uniform, bcrypt cost is 12, passwords are capped at 72 bytes, Google `email_verified` is required (T1.5 tests).
- [ ] `go test -race ./...` runs in CI.
