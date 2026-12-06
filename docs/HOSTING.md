# Hosting sylvan-library

The maintainer's runbook for the deployed instance: what is running, how to
deploy, refresh, back up, watch, and roll back. Written for one maintainer
hosting one instance that friends log into. History and design arguments
live in the ADRs and in git; this file is what you would open at a terminal.

## The shape

- **Fly app `sylvan-library`**, region `iad`, live at
  <https://sylvan-libraries.com>. Two machines: the **app** (one `mtglab`
  binary, the Dockerfile's image) and the **forge-worker**
  (`Dockerfile.forge`: the same binary as `mtglab forge-shim` beside a JVM
  and Forge). `fly.toml` is the only Fly-specific file and carries no
  secrets, ever.
- **One volume** (~3 GB), mounted on the app machine at `/data`:
  - `mtg.duckdb` — the card pool. Rebuildable in one command; never backed
    up, never committed.
  - `app.db` — accounts, sessions, tokens, the visitor and Claude ledgers,
    the sim cache. **Irreplaceable.**
  - `/data/decks` — the library. The only standing copy anywhere (ADR 30).
    **Irreplaceable.**
  - `/data/cache` — derived media (card-art motion). Regenerable from the
    dev machine.
- **Secrets travel by environment**: `.env.example` documents the names,
  `fly secrets set` carries them deployed. The binary reads the plain
  environment — there is no dotenv loading.
- One machine and one volume means a deploy stops the instance and starts
  its replacement: **every deploy is a few seconds of downtime.**
- **Stopping is a twenty-second budget the platform has to honour.** `serve`
  gives requests already in flight `shutdownGrace` — 20s — and only then runs
  `door.Close`, which flushes the visitor ledger and hands back `app.db` and
  the card pool. Fly's default `kill_timeout` is **5 seconds**, so until
  2026-08-27 the platform killed the app a quarter of the way into its drain
  and the close work never ran at all: a busy deploy silently lost whatever
  the ledger had counted since its last write. `fly.toml` sets `30s` now, and
  `TestTheStopHasLongerThanItNeeds` parses both numbers and holds them in
  order. It is a ceiling rather than a delay — the app exits the moment it has
  drained — so it does not lengthen an ordinary deploy.

## Deploying

**A push to `main` whose checks are green deploys itself** (ADR 23). The
`deploy` job needs every other job, so nothing red can ship. Expect ~10
minutes after a merge, most of it the `image` job. To redeploy without
merging (after a `fly secrets` change, say): Actions → *tests* → **Run
workflow** — it runs the whole suite first, deliberately.

The deploy is not done when `flyctl` exits: the job then requires the live
instance to answer `/api/health` with 200, `"pool": true` and a non-zero
deck count — a fresh or unmounted volume fails the last two, which are the
ones that matter.

**A failed smoke test does not roll back.** The schema ladder is
forward-only, so an automatic revert can leave things worse than what it
reverted from. Roll back by hand, eyes open:

```bash
fly releases --app sylvan-library
```

```bash
fly deploy --image <image-ref-from-above>
```

**A schema change deserves ceremony.** The ladder applies itself on the
first boot after the deploy, forward-only, with nobody watching. Land a
schema change on its own branch, merge it when you can watch it, and take
an `app.db` backup first (below).

### The deploy token

CI authenticates with the `FLY_API_TOKEN` repository secret — an
app-scoped deploy token, one-year expiry, named so `fly tokens list` means
something. **It expires 2027-08-14**; when it does, merges keep landing and
the deploy job goes red, so `main` and the instance diverge. Rotate with:

```bash
fly tokens create deploy -a sylvan-library -n github-actions-deploy -x 8760h
```

```bash
gh secret set FLY_API_TOKEN --repo aasquier/sylvan-library
```

### Dependabot and the bundle

`web_dist/` is committed and CI refuses a PR whose bundle does not match
its source. Dependabot moves the two npm manifests and cannot run the build,
so every frontend bump that changed emitted bytes (#427, #523, #556) went
red on that gate with the whole suite green above it. The `frontend` job now
rebuilds the bundle on a Dependabot run and pushes the commit to the bot's
branch itself — **with its own token**, because a push made with the
workflow's `GITHUB_TOKEN` starts no checks and would park the PR on a commit
nothing had tested.

The token is `DEPENDABOT_BUNDLE_TOKEN`: a fine-grained personal access token
on `aasquier/sylvan-library` only, with **Contents: read and write** and
nothing else, stored as a **Dependabot** secret rather than an Actions one
(a run Dependabot starts sees only the Dependabot store). Set a one-year
expiry; when it lapses, Dependabot's frontend PRs go red again with a step
that names this section. Mint it at
<https://github.com/settings/personal-access-tokens/new>, then:

```bash
gh secret set DEPENDABOT_BUNDLE_TOKEN --app dependabot --repo aasquier/sylvan-library
```

Never comment `@dependabot rebase` or `recreate` on a PR after the bundle
commit lands — either throws that commit away and the PR is red again.

## Refreshing the pool

Scryfall publishes daily; monthly by hand is plenty. `/api/health` says
when a refresh is *mandatory*: `pool_stale` is true when the volume's pool
predates a column the code now reads, and the affected surfaces degrade to
"we do not know" until somebody runs:

```bash
fly ssh console -C "mtglab data refresh"
```

**Or press the button.** `/admin` → **Upkeep** starts the same refresh as a
background job on the instance, which is ADR 6's own plan for this ("an
authenticated admin endpoint that starts a refresh as a background job") and
runs the same `pool.Refresh` sequence the command above does. It is the right
choice when you are away from a terminal and the wrong one when you want to
watch the phases go by — the page shows five beats and a bar, the terminal
shows the file names and the row counts.

Three differences worth knowing before you press it:

- **The page cannot pass `--oracle-only`.** The button always does the full
  refresh, printings included. Use the command when you want the small one.
- **The app shuts its own library first.** A refresh started from inside the
  serving process cannot open the writer while that process holds the file
  read-only — DuckDB refuses a same-process second open outright rather than
  making it wait — so the job seals the pool, waits up to a minute for
  readers already inside to finish, and hands the file back when it is done.
  Card lookups answer "no pool" for the duration, which is ADR 6's expected
  behaviour said out loud on the page before you commit.
- **One at a time, whoever asks.** A second press, a second tab or a second
  device is refused and pointed at the run already going; a page reloaded
  mid-refresh follows it rather than offering to start another. That guard is
  per process, which is the scope the write lock actually has.
- **The job is the instance's, not the tab's**, and it dies with the process
  rather than with the browser — jobs are in memory by design. Closing the tab
  is safe today because the app machine is held up (`auto_stop_machines` is
  off, `min_machines_running` is 1). **Re-read this bullet if that ever goes
  back to `suspend`**: an idle machine with nobody polling could suspend
  mid-gathering and resume it on the next request, which is a pause rather
  than a loss, but "leave the page" would stop being the whole truth.

**One reader does not raise `pool_stale`, and it is the newest one.** The
deck page's token section reads `oracle_cards.all_parts` — what each card
creates, which is how "what does this deck make" is answered from a chosen
printing rather than by looking a name up. A pool built before that column
cannot answer, and the section says so in its own words rather than claiming
the deck makes nothing. It is deliberately *not* wired into `Stale`: the
frozen refresh corpus records no `all_parts` on any card, so a freshly built
pool would read as stale for a column it had correctly loaded as empty. So
after any deploy that first shipped the column, run the refresh above once,
by hand — nothing else will prompt for it.

Facts about that command worth knowing at the terminal:

- **It is transactional.** The delete and the reload of each table share
  one transaction, so a killed refresh leaves the *old* pool intact, not an
  empty one.
- **It tidies the download shelf.** Once the rows are in, the refresh deletes
  the older dated copies of the kinds it just loaded and says what it took:
  `swept 5 older bulk files (243,142,880 bytes freed)`. Nothing did that
  before, so `/data/scryfall` grew by half a gigabyte a run. It sweeps nothing
  after a refresh that *failed* (the previous copy is the only local rollback
  for rows still in the pool), nothing of the printings after `--oracle-only`
  (that run never read them), and nothing that is not exactly
  `<kind>-<date><suffix>` — a `.part` in flight, a file you decompressed by
  hand, and anything else in that directory are left alone. **A run whose
  download was skipped still sweeps**, which is how a shelf that grew before
  this existed is reclaimed: run the refresh once, and the pile goes whether
  or not Scryfall published today.
- **It is fast now**: ~27 seconds end to end on a dev Mac, and **41 seconds
  on the app machine's shared core, measured 2026-09-13** including the SSH
  connect. "Budget minutes" stood here until somebody ran one and looked;
  budget a minute.
- **It builds a new file and renames it into place**, rather than emptying
  and refilling the served one. You will see a `mtg.duckdb.rebuilding` beside
  the pool while a refresh runs; it is gone by the end, and a stray one is a
  run that died — harmless, and the next refresh clears it.

  This is why: the old in-place reload deleted and re-inserted inside one
  transaction, and DuckDB keeps the emptied pages forever. Measured
  2026-09-13, the source data grew 0.3% over a fortnight while `mtg.duckdb`
  grew 16.8% to 261,894,144 bytes — and a from-scratch build of *the very
  same rows*, same loader and same bulk files, came to **54,538,240**. Four
  fifths of the served pool was dead pages, and roughly 37 MB of nothing was
  accruing per refresh. **The first refresh after this landed reclaims all of
  it in one go**, so expect `mtg.duckdb` to drop by about 200 MB and then
  hold steady at each refresh rather than climbing.

  Two consequences worth knowing at the terminal. **A refresh now needs room
  for both copies** — the old pool plus the new one — which at present is
  about 320 MB against `/data`'s 3 GB, but is the number to check first if a
  refresh ever fails for space. And **a failed refresh no longer touches the
  served pool at all**: the rows go into the build file and the rename is the
  last act, so a run that dies at any point, including one whose machine
  disappears, leaves the library exactly as it was.

  `price_history` is carried across by hand, because it is append-only and no
  bulk file could put it back. If you add a table to the pool that a refresh
  cannot fill from Scryfall, add it to `carried` in
  `go/internal/pool/rebuild.go` or the next refresh will destroy it.
- **It needs the writer's lock.** The app holds a shared DuckDB lease that
  expires within ~10 s of nobody using the pool; health checks do not renew
  it. If the refresh reports the pool busy repeatedly, something is really
  using it.
- **`fly ssh` output lags badly.** Progress is on the volume: a growing
  `.wal` is work in progress; a `.wal` that collapses while the database
  jumps is a phase committing.

  ```bash
  fly ssh console -C "sh -c 'date -u +%T; ls -l /data/mtg.duckdb /data/mtg.duckdb.wal'"
  ```

- **A dead SSH session is not a dead job.** Check `/api/health` before
  concluding anything. This bullet used to say `auto_stop_machines` is
  `suspend` and that a machine could suspend mid-command; `fly.toml` has
  said `"off"` with `min_machines_running = 1` since the button landed, and
  the bullet fifty lines above it said so correctly the whole time. Two
  bullets in one section disagreeing is what doc rot looks like from the
  inside — corrected 2026-09-13. If autostop ever goes back, the
  suspend-and-resume caveat comes back with it.
- **Whatever ran over `fly ssh` ran as root.** The entrypoint re-chowns
  `/data` at boot; `fly machine restart <machine-id>` hands the volume
  back immediately.

**A full refresh records the prices it loaded**, into `price_history`, as part
of the rebuild — so the history gains a point every time the numbers actually
move and you need do nothing. `mtglab data snapshot` still exists for
recording a day by hand, and both are safe to repeat: the key is
(snapshot_date, printing_id) and the write replaces, so refreshing twice on a
Tuesday leaves one Tuesday holding the later prices.

This used to be yours to remember, and the reason it no longer is, is worth
stating: **nothing but the loader ever writes `printings.price_usd`.** Between
one refresh and the next every price in the pool is a constant, so a snapshot
taken on any other day records the same figures again under a new date — a
repeated reading of a stopped clock rather than history. Left to memory the
instance had accumulated exactly two days by 2026-09-14, and they were
seventeen days apart. An `--oracle-only` run records nothing, correctly: it
never touched a price.

## Backups

Two things on the volume are irreplaceable: **`app.db`** (accounts,
password hashes, email addresses, both ledgers) and **`/data/decks`** (the
library, including rationales friends wrote, which rule 4 says nobody may
regenerate for them). The pool needs no backup — one command rebuilds it.

`app.db`, online and safe while the app serves:

```bash
fly ssh console -C "mtglab data backup /data/app-backup.db"
```

```bash
fly ssh sftp get /data/app-backup.db ./backups/app-$(date +%F).db
```

```bash
fly ssh console -C "rm /data/app-backup.db"
```

The third line is not tidiness: left behind, that file is a second complete
copy of every password hash sitting on the box indefinitely. The command
prints the schema version it copied — the number you want recorded when the
reason for the backup is a migration about to run. It refuses an existing
destination, and never plain-copies a live database (WAL can tear a `cp`).

The decks are plain YAML — no ceremony, just copies:

```bash
fly ssh sftp get /data/decks ./backups/decks-$(date +%F)
```

Keep `backups/` out of the repository; the copies hold password hashes and
email addresses (ADR 16).

**Fly separately snapshots the volume daily** — five-day retention, on a
clock that knows nothing about deploys, so the boot most at risk (a schema
migration after a merge) is the one guaranteed not to have a fresh
snapshot.

```bash
fly volumes list --app sylvan-library
fly volumes snapshots list <volume-id>
```

### The restore drill — walked 2026-09-13

**Measured recovery time: 96 seconds**, from picking a snapshot to the app
serving the whole library. The drill ran into a throwaway app rather than
the live one, which is the only shape worth repeating: nothing it does can
reach `mtglab_data`, and destroying the app at the end takes the machine and
the forked volume with it.

```bash
fly apps create sylvan-library-drill --org personal
fly volumes create mtglab_data --app sylvan-library-drill --region iad --size 3 \
  --snapshot-id <newest-snapshot-id> --yes
fly machine run registry.fly.io/sylvan-library:<current-deployment-tag> \
  --app sylvan-library-drill --region iad --name drill-restore \
  --volume mtglab_data:/data --vm-cpu-kind shared --vm-cpus 2 --vm-memory 1024 \
  --restart no -e MTGLAB_DATA_DIR=/data -e MTGLAB_DECKS_DIR=/data/decks
fly logs --app sylvan-library-drill --no-tail   # read the configuration line
fly apps destroy sylvan-library-drill --yes     # takes machine + volume with it
```

Set **no secrets** on the drill app. It needs the volume and the binary and
nothing else, and a throwaway app holding a copy of the Anthropic key is a
worse outcome than never having drilled. The image pulls across apps inside
the org, so the tag is the one production is serving.

What the walk proved: the boot line reported `schema=17 pool=present`, the
25 deck directories came back and the four sampled decks validated
`0 error(s)`, all three accounts restored with their state, addresses and
the admin marker intact, and ext4 replayed the snapshot's journal on mount
without intervention (`recovering journal` → `clean`). A from-nothing pool
rebuild on the restored volume took 25 seconds, which is the evidence for
"the pool needs no backup" above.

**What a drill here can never prove, and the rule that needs to know it.**
The standing rule is that a drill older than the newest schema migration is
due, because the ladder is forward-only and a restore crosses it. Retention
is five days. Rungs 0015–0017 landed 2026-09-06, so by the time this drill
ran *every surviving snapshot already sat at rung 17* and no migration
actually ran — the restore read the ladder rather than climbing it. That is
not a gap in the drill, it is arithmetic: **a snapshot can only ever exercise
a migration landed in the last five days.** So the rule to keep is the narrow
one — after landing a schema migration, drill within five days or accept that
that rung will never be rehearsed — and the manual `app.db` backup above,
which has no retention clock, is what covers the rest.

## Decks, the laptop, and derived media

**The volume is the only library** (ADR 30). A laptop checkout keeps no
decks: local work pulls one, treats it as scratch, deletes it after.

```bash
fly ssh sftp get /data/decks/<slug>/deck.yaml ./decks/<slug>/deck.yaml
```

`sftp put` silently overwrites what the instance has — do it only when the
deck page's History tab (ADR 28) says nothing landed there meanwhile.

Card-art motion derivatives (ADR 32) are built on the dev machine by the
media toolbox (`tools/`): `cardmotion sync` sweeps every deck's commander
against the cache and builds what is missing, from the printing the deck
actually shows. Push the finished derivatives up; they arrive root-owned
and the next boot re-chowns them:

```bash
fly ssh sftp put -r data/cache/cardmotion /data/cache/cardmotion
```

Nothing under `/data/cache` needs backing up — a lost cache regenerates
from the same pool, and the deck pages simply show stills until it does.

**One entry is the exception, and it is the only one that cannot be
regenerated:** `cardmotion/grand-coliseum-daynight/` is the Coliseum's banner,
rendered outside the toolbox and pushed by hand. `cardmotion sync` will not
rebuild it; losing it costs the banner, and the room falls back to Critchlow's
still exactly as it did before the loop existed. Keep the source file
somewhere that is not this volume.

```bash
fly ssh sftp put -r data/cache/cardmotion/grand-coliseum-daynight \
  /data/cache/cardmotion/grand-coliseum-daynight
```

## Watching it

```bash
fly logs
fly status
fly machine list
```

Two health paths, and the difference is the point: **`/api/health`** is the
instance's own — pool present, tables counted, deck count, `pool_stale`, plus
the four sickness readings below — and is what Fly's checks, the image's
`HEALTHCHECK` (`mtglab probe`) and the deploy's smoke test ask.
**`/door/health`** answers `{"ok": true}` whenever the process is up at all:
liveness with no opinion about the stores behind it.

**Four of `/api/health`'s keys are about sickness rather than liveness, and
the status stays 200 for all of them** — because Fly stops routing to a
machine whose check fails, and with one machine that turns a broken login into
a dark site. Whatever is watching from outside decides what is worth waking
somebody for:

- **`app_db`** — `true` it opened and answered, `false` there is a file and it
  will not (half a restore, a corrupt header: every login on the instance is
  failing while the card pool looks perfect), `null` this instance has no auth
  database at all, which is not a fault.
- **`disk_free_mb`** — the volume's headroom, or `null` when the read could
  not be made. Never `0` for an unanswered read: a monitor cannot tell a full
  volume from a question nobody asked.
- **`pool_age_days`** — how many whole days ago the rows the library was built
  from were **published**, off Scryfall's own stamp on the bulk files in
  `/data/scryfall`. Not the pool file's age: a rebuild rewrites `mtg.duckdb` and
  does not make month-old rows younger. For a shelf holding both kinds it is the
  **older** of the two, because a run that loaded only the oracle half leaves
  prices and printings exactly as behind as they were. `null` when nothing can
  say — no shelf, no dated file, or a clock that has not synchronised and makes
  the arithmetic negative; never a small number for a question nobody could
  answer. This is the reading `pool_stale` cannot give you: that flag asks
  whether the pool predates the *columns* this binary reads, so it says `false`
  for a library of any age at all. The fix is `mtglab data refresh`.
- **`schema_version`** — the rung `app.db` is actually on, to compare against
  the ladder's height. The ladder applies on boot and is forward-only, so a
  number below it after a deploy is the migration that did not run.

Most of what the three commands answer is on **`/admin`**, signed in as an
admin, no terminal needed: the box's account of itself (process and machine
memory, load, the volume's free space, what every store weighs), the
visitor ledger (requests per day by status class and route template — a
census, never a surveillance), and Claude's ledger (tokens per mode,
honestly labelled a floor on the bill).

**The spend, from a terminal**, when a browser is not to hand — and it is
the same roll-up the panel renders, from the same code, so the two cannot
drift apart:

```bash
fly ssh console -C "mtglab claude usage"
```

Both axes (which surface spent it, which Claude spent it), tokens, and
dollars beside the models. Each stretch of a window is priced at the rates
that were in force while it was being spent, so a window crossing a price
change is not repriced at this morning's. `--since 2026-09-01` narrows it.
The figure stays a floor: cache writes bill above input and are recorded
nowhere. A model with no rate in the table is named here rather than
charged at nothing, which is what `/admin` sends you to a terminal for.

The far-seeing glass on `/admin` needs one secret — a read-only platform
token — and stays absent until it has one:

```bash
fly tokens create readonly
```

```bash
fly secrets set FLY_METRICS_TOKEN=<the token>
```

**Alerting lives in Grafana** (Fly auto-provisions it at
<https://fly-metrics.net>), because an alert must fire when nobody is
looking at a page. The two rules worth having: instance memory sustained
above ~85%, and a 5xx rate at the edge above a handful per minute — the
second catches a deploy that booted broken, including a schema migration
that failed on boot.

Memory is the number to watch on the app machine. If OOM kills appear, the
likely causes in order: a large game sweep, Argon2 memory during a login
burst, `data refresh` holding the bulk file. Scale memory before
optimising.

## Accounts

Auth is invite-only; there is no self-signup. The maintainer account is
reconciled at boot from `MTGLAB_ADMIN_EMAIL` (ADR 17), and everything else
— invites, resets, deletions — is the Admin page. `mtglab users` exists for
the same operations at a terminal.

**A sent invite is one the mail provider's dashboard shows.** The Admin page
and `mtglab users invite` both report a send the moment the sender accepts
it, and one of the two senders is the development console, which "accepts"
by printing the message to stderr. On the instance stderr is `fly logs`, so a
banner reading `no RESEND_API_KEY set, so this message was NOT sent` in the
log — followed by a recipient address and a live claim link — is not a
missing key: it is the door having been handed no mail settings at all, and
it is the ADR 16 breach in person. Found 2026-12-06, after three and a half
months in which the deployed instance mailed nothing and reported every send
a success (the two Admin-page symptoms were *was invited* on screen and no
event on the provider's Emails page). `doorConfigFor` in `cmd/mtglab/ui.go`
is now the one place the door is handed its settings, a test walks it
against the configuration field by field, and the API refuses the console
whenever auth is on whatever its mail settings say. If that banner ever
appears again on the instance, the links in it are live until claimed or
re-issued; re-issue them.

**Three of `app.db`'s tables clean themselves, and nobody has to remember
to.** The door hires a sweeper beside the night runner and starts it as it
stands: one pass immediately, then one a day, over expired sessions, spent
invite and reset links, and rate-limit windows older than a day. Nothing is
taken that anything could still read — a lapsed window is already no window
at all to the limiter — and a purge that fails is logged and left for
tomorrow rather than taken as a reason to refuse to serve. Each pass says
what it removed, so the record is in the log:

```bash
fly logs | grep "the accounts database was swept"
```

Zeros are the ordinary answer on an instance swept yesterday. The one table
that grows without anybody signing up is `login_attempts` — its rows are
keyed per client address rather than per account — and it is the reason this
runs at all.
