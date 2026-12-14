# WholeFlow — Shop Outstanding (TallyPrime) with Cloud Sync

One executable, `wholeflow.exe`, one process, one port, one login:

- **Web app** (http://127.0.0.1:8080): dashboard, shop list, shop detail with reconciled transaction summary, outstanding report, suppliers (payables), purchase register with item lines, inventory with purchase history per item, CSV/Excel export — read live from a running TallyPrime. Suppliers, purchases (with item lines) and inventory are also synced to the cloud (migration `0003_purchasing.sql`).
- **Cloud Sync** (the app's *Cloud Sync* page): connect this PC to its business on the WholeFlow server with a **reference key + activation code**, select which Tally companies to synchronise, run and monitor the **background sync** that upserts shops, balances and transactions into the cloud every few minutes for the Owner and Staff phone apps.
- **Login for everything.** The app is for the developer/administrator only: every page and every API call requires a login. Log in with your **WholeFlow account** (email + password, checked by the WholeFlow server at **every** sign-in). There is **no local account and no offline login** (both removed in 0.4.1), so the app can't be opened without the server. Once signed in, the session lasts 12 hours, even if the internet drops. There is no first-run account step either. The business owner and staff never use this app; they use the mobile app against the cloud.
- **Runs unattended in the background.** Installed as the Windows service **WholeFlow** it starts at every boot, before anyone logs in, with no window. Where Administrator rights are not available, `autostart` starts it hidden at every logon instead. Nobody has to open anything for the sync to run. See [Deploying on a client PC](#deploying-on-a-client-pc).

**Nothing is ever written to Tally**, and Tally's data files are never touched. This is enforced in code, not just by convention:

- The app talks to Tally only over Tally's HTTP/XML port, through one private function in `internal/tally/client.go`. No other code can send anything to Tally, and the app never opens Tally's data folder.
- Before any request leaves the app, `internal/tally/readonly.go` checks it against an allow-list. The header must say `TALLYREQUEST=Export`, `TYPE=Collection`. Only collection-definition elements may appear, and formulas may call only five read-only functions. Anything else is refused with `TALLY_WRITE_BLOCKED`, logged, and never sent. That covers imports, `TALLYMESSAGE` data, `ACTION`s, report or function definitions and unknown `$$` functions.
- Names typed by users or read from Tally (company, ledger, item) only ever travel as escaped text, so they cannot turn into Tally commands. A name containing `$$` is refused rather than sent.
- Tests (`internal/tally/readonly_test.go`) run every real request through the check and prove that write-shaped requests are blocked before they reach the port.

The only third-party dependency is `golang.org/x/sys` (Windows service and DPAPI).

```
TallyPrime  ──HTTP/XML──▶  wholeflow.exe (this PC: web app + sync)  ──HTTPS──▶  WholeFlow server (api.jitsuji.xyz/b/<business>)  ──▶  Owner / Staff apps
```

## Build

```powershell
go build -o bin\wholeflow.exe ./cmd/server
```

Tests (Windows Application Control on this PC blocks test binaries in `%TEMP%`, so point Go's temp dir inside the project):

```powershell
$env:GOTMPDIR = "F:\WholeFlow\bin\gotmp"; New-Item -ItemType Directory -Force $env:GOTMPDIR | Out-Null
go test ./...
```

## Run

```powershell
.\bin\wholeflow.exe                  # foreground: web app + sync at http://127.0.0.1:8080  (Ctrl+C to stop)
.\bin\wholeflow.exe run -background  # same, but hidden: no console window; returns at once. Stop with "stop"
.\bin\wholeflow.exe check            # Tally + cloud connection test, prints status and exits  (also -check)
.\bin\wholeflow.exe install          # Windows service "WholeFlow": starts at boot, hidden (Administrator); re-run to upgrade
.\bin\wholeflow.exe autostart        # no Administrator: start hidden at every logon of this user  ("autostart off" removes it)
.\bin\wholeflow.exe status           # service / autostart / process state + cloud sync state per company
.\bin\wholeflow.exe start | stop | restart   # the service if installed, otherwise the background process
.\bin\wholeflow.exe sync | config | uninstall
```

Cloud sync in one minute: run the app → open http://127.0.0.1:8080, log in with your WholeFlow account → Cloud Sync → reference key + activation code → Connect → Test cloud connection, discover & tick companies, Save settings, Sync now, enable background sync, Save settings → `install`. This is the only way to connect: the older direct connection (cloud URL + service key) was removed in 0.5.0.

Data lives in `%ProgramData%\WholeFlow` (`config.json` with the key DPAPI-encrypted, `state.json`, `logs\app.log`).
Environment variables / `.env` override the file (see `.env.example`). `CLOUD_PROVIDER=memory` is a dry run.

While the service runs from `bin\wholeflow.exe`, `go build` cannot overwrite that file: build to another name, or `wholeflow.exe stop` first and `install` (Administrator) afterwards to pick up the new build. Because the service runs as LocalSystem, `install` refuses an exe outside Program Files; on a development PC add `-allow-any-location`.

The data folder is locked to SYSTEM, Administrators and the account the app runs as; the app sets this on every start. With the service installed, run `status`, `sync`, `check` and `config` from an **Administrator** console. A normal console gets "access denied".

## Deploying on a client PC

Goal: the customer's Tally PC syncs to the WholeFlow server on its own, every few minutes, from the moment Windows starts, with nothing to open and no window on screen.

First find which case you are in. On the client PC, look for `C:\Program Files\WholeFlow\wholeflow.exe`, or run `"C:\Program Files\WholeFlow\wholeflow.exe" status` from an Administrator console; it prints the version.

| Case | What you see | Follow |
|---|---|---|
| **1. First time** | No `C:\Program Files\WholeFlow` and no WholeFlow service | [Case 1](#case-1-first-time-install) |
| **2. Older version installed** (0.2 / 0.3, connected directly with a cloud URL and service key) | `status` shows a version below 0.4.0, or the PC was never connected with a reference key | [Case 2](#case-2-pc-already-has-an-older-version) |
| **3. Already on 0.4+, just a newer release** | `status` shows 0.4.0 or later | [Rolling out an update](#rolling-out-an-update) |
| **4. Replacement or second PC** for a business that is already connected | — | [Case 4](#case-4-replacement-or-second-pc) |

### Before you start (every case)

1. **The business exists on the WholeFlow server.** In https://admin.jitsuji.xyz → **New business**. The result screen shows the **reference key** and a first **activation code**. For a business that already exists: open it → **Add a Tally PC** gives a new activation code. Codes work **once** and expire after **48 hours**.
2. **The release package.** On your PC: `powershell -ExecutionPolicy Bypass -File deploy\Build-Release.ps1` produces `dist\WholeFlow-<version>.zip` (see [Rolling out an update](#rolling-out-an-update)). Copy it to the client PC (USB, WhatsApp Desktop, AnyDesk file transfer).
3. **Your WholeFlow installer account** (email + password; admin app → Admins → add an *installer*). Use an installer account on customers' PCs rather than a full admin login: it can only sign in to the PC's page, not the admin app. It signs in on the PC's page. Every sign-in needs internet, because the server checks it each time.
4. **An Administrator account on the client PC**, for the UAC prompt. Without one, use [logon autostart](#b-logon-autostart-no-administrator) instead of the service.
5. **TallyPrime in server mode**: Help (F1) → Settings → Connectivity → Client/Server configuration → *TallyPrime acts as* = **Server** (or Both). Note the port; the app reads it from `tally.ini`. The company must be open in Tally for a sync to work.

### Case 1: first-time install

1. **Extract** the zip on the client PC (right-click → *Extract All*, e.g. to `Downloads\WholeFlow-0.4.0`). Run from the extracted folder, not from inside the zip.
2. **Double-click `Install-WholeFlow.cmd`** and accept the UAC prompt. If Windows SmartScreen warns about an unknown publisher: *More info* → *Run anyway*. The script:
   - copies the exe to `C:\Program Files\WholeFlow`;
   - registers and starts the Windows service **WholeFlow** (delayed automatic start, restarted on failure);
   - opens http://127.0.0.1:8080.
3. **Sign in** with your WholeFlow admin account (email + password).
4. There is **no local account and no offline login**. The server checks every sign-in, and nothing stored on the PC can open this page, so a subscription can't be bypassed on the PC. The background sync never needs a login.
5. **Cloud Sync page** (menu *Cloud Sync*):
   1. **Step 1 · Connect to WholeFlow**: enter the **reference key** and the **activation code**, then click **Connect**. It shows *Connected to <business>* and the plan's company limit.
   2. **Step 2**: click **Test cloud connection**. Expect OK and the business name.
   3. **Step 3**: click **Test Tally & discover companies**, then tick the companies to sync (up to the plan's limit). If Tally made a new company for a new financial year, do not tick it: sync the old one a last time, then click **Link to existing…** beside the new one. History, visits, sites and staff access stay, and it still counts as one company.
   4. **Step 4**: click **Save settings**.
   5. **Step 5**: click **Sync now**. The first sync uploads everything, which takes about half a minute to a few minutes per company.
   6. **Step 4** again: tick **Background synchronisation enabled** and click **Save settings**.
6. **Check on the PC**: close the browser and reboot. Without opening anything, wait a few minutes, then from an Administrator console:
   ```powershell
   & "C:\Program Files\WholeFlow\wholeflow.exe" status
   ```
   Expect `Windows service: running (automatic start)`, `Process: running as service, version 0.4.0`, *Connected to <business>*, and a `Last successful sync` per ticked company (Tally must be open).
7. **Check in the admin app**: the business page → *Tally PCs* lists this PC with its version and *last seen*. The owner's phone app shows the data after a pull-to-refresh.

### Case 2: PC already has an older version

Versions before 0.4.0 connected directly to a cloud project with a URL and a service key. That connection is no longer supported: from 0.5.0 on, every PC connects only to the WholeFlow server. The update keeps the ticked companies and sync options, removes the old connection from `config.json`, and the PC does not sync until it is connected with a reference key.

Do this once the business exists in the admin app.

1. Optional safety copy, from an Administrator console: `Copy-Item C:\ProgramData\WholeFlow C:\WholeFlow-backup -Recurse`.
2. Extract the new zip and double-click **`Install-WholeFlow.cmd`** (accept UAC). It prints `Upgrading WholeFlow 0.3.x -> <new>`. It then stops the service, waits for Windows to release the old exe, copies the new one, restarts the service and prints `status`, which says the PC is *not connected*.
3. Open http://127.0.0.1:8080 and **sign in with your WholeFlow installer (or admin) account** (email + password; needs internet). The PC's **old local account** (the one created at first run, usually `admin`) **no longer works**: it is deleted from `config.json` at start.
4. Cloud Sync → **Step 1 · Connect to WholeFlow**: enter the **reference key** and **activation code**, then click **Connect**.
5. Click **Test cloud connection**. Check the ticked companies are still right: the plan's limit applies, and the page refuses more than the plan allows. Click **Save settings**.
6. Click **Sync now**. The first sync is automatically a **full** one: the app sees a new cloud company and starts its markers from zero, so all history goes up. It takes a few minutes per company.
7. Make sure **Background synchronisation enabled** is still ticked, then click **Save settings**. Check `status` and the admin app's *Tally PCs* list, as in Case 1 steps 6–7.
8. Afterwards owner and staff install the **hosted** phone apps and connect with the **reference key**. Their old mobile logins do not carry over: the owner signs in with the login from the admin app's *New business* screen, then recreates staff in the Owner app (Settings → Staff).

If an old `.env` sits next to the exe or in `C:\ProgramData\WholeFlow`, its cloud lines (`CLOUD_PROVIDER`, `BUSINESS_ID`, the old URL and key) are now ignored; delete them.

**Going back:** not supported below 0.4.0, because older versions don't understand a reference-key connection. Going back to 0.4.x keeps the connection.

### Case 4: replacement or second PC

- **Replacement PC** (old PC broken or sold):
  1. In the admin app → business → **Add a Tally PC** for a new activation code.
  2. Install on the new PC as in Case 1.
  3. Then **Revoke** the old PC in *Tally PCs*. A revoked PC stops syncing immediately and shows "This PC's access was revoked".
- **Second PC of the same business** (e.g. another branch with its own Tally companies): use a new activation code from **Add a Tally PC** and the same reference key. Each PC must have a different Windows computer name. The plan's company limit counts each business's companies.

### A. Windows service by hand

Use this if the script cannot be used. From an Administrator console:

```powershell
New-Item -ItemType Directory -Force "C:\Program Files\WholeFlow" | Out-Null
Copy-Item "<extracted folder>\wholeflow.exe" "C:\Program Files\WholeFlow\" -Force
& "C:\Program Files\WholeFlow\wholeflow.exe" install     # registers or upgrades the service and starts it
& "C:\Program Files\WholeFlow\wholeflow.exe" status
```

Then continue with sign-in and Cloud Sync (Case 1, steps 3–7). Remove later with `Install-WholeFlow.cmd -Uninstall`; add `-PurgeData` to delete `C:\ProgramData\WholeFlow` too.

### B. Logon autostart (no Administrator)

|  | **Windows service** (recommended) | **Logon autostart** |
|---|---|---|
| Needs | An Administrator account once | Nothing |
| Starts | At boot, before anyone logs in | 20 s after the Windows user logs in |
| Runs as | LocalSystem, hidden | The logged-in user, hidden |
| Survives crashes | Restarted by Windows (30 s, 60 s, 5 min) | Started again at next logon |

1. Copy `wholeflow.exe` to a permanent folder the user can read, e.g. `C:\Users\<user>\WholeFlow` (not Downloads or a USB stick).
2. Open a normal console in that folder and run `.\wholeflow.exe autostart`. This registers the Task Scheduler task **WholeFlow** for the current Windows user (runs `wholeflow.exe run -background` at logon) and starts the app hidden right away.
3. Sign in and set up Cloud Sync as in Case 1, steps 3–5.
4. Check: log off and on again, wait half a minute, then run `.\wholeflow.exe status`. Expect `Logon autostart: ready` and `Process: running as background`.
5. **Updating such a PC**: log in as that user, run `.\wholeflow.exe stop` in the program folder, overwrite `wholeflow.exe` with the new one, then run `.\wholeflow.exe start`.

The app then runs only while that user is logged in; a locked screen is fine, a logged-off PC is not. `.\wholeflow.exe autostart off` removes the task. Running `install` later (Administrator) replaces the task with the service.

### When something is wrong

| Message or symptom | What to do |
|---|---|
| "This activation code is wrong, already used or expired. Ask for a new one." | Admin app → business → **Add a Tally PC** for a fresh code. Codes work once, for 48 hours. |
| "No business has this reference key" | Copy the key again from the admin app; case and spaces don't matter. |
| "Your plan allows N companies. Ask WholeFlow support to upgrade." | Untick a company, or change the business's plan in the admin app. |
| "Subscription ended — sync paused" | Record the payment in the admin app. The PC resumes by itself within a few minutes. |
| "This PC's access was revoked. Connect again with a new activation code." | It was revoked in the admin app. Give it a new activation code if that was a mistake. |
| "Cannot reach the WholeFlow server to check your login…" | The PC has no internet, or the server is down. Every sign-in needs the server; there is no offline or local login. The background sync carries on by itself. |
| Tally shows *Not connected* | TallyPrime must be open with the company loaded and in Server mode. Check the port on the *Tally Status* page, and set `TALLY_PORT` in `.env` if it differs. |
| Port 8080 already in use | Put `APP_ADDR=127.0.0.1:8090` in a `.env` next to `wholeflow.exe` before installing. |
| `status` says "access denied" | Run it from an **Administrator** console when the service is installed. |
| Anything else | `C:\ProgramData\WholeFlow\logs\app.log`, or the log at the bottom of the Cloud Sync page. |

### Daily operation

The customer sees nothing: no window, no tray icon, no login. Sync runs every interval (default 5 minutes) while Tally is open. `wholeflow.exe status` shows what is happening; `C:\ProgramData\WholeFlow\logs\app.log` has the details; http://127.0.0.1:8080 shows the dashboards and the Cloud Sync log behind the admin login. If port 8080 is taken on that PC, put `APP_ADDR=127.0.0.1:8090` in the `.env` next to the exe before installing.

### Rolling out an update

An update replaces only `wholeflow.exe`. The Cloud Sync settings, the encrypted PC key and the sync progress all live in `C:\ProgramData\WholeFlow` and are kept, so there is nothing to set up again.

**On your PC, once per release:**

1. Raise the version in `internal/syncer/settings.go` (`const Version`, e.g. `0.3.0` → `0.3.1`). It is how you tell an updated PC from an old one.
2. Build the package. This runs `go vet` and `go test` first and stops if anything fails:
   ```powershell
   powershell -ExecutionPolicy Bypass -File deploy\Build-Release.ps1
   ```
   Result: `dist\WholeFlow-<version>.zip` with `wholeflow.exe`, `Install-WholeFlow.cmd` / `.ps1`, `README.txt`, `.env.example` and `migrations\`. The script prints the exe's SHA-256 so you can check the copy on the client.
3. **Database first.** If the release adds a file under `db/migrations/`, apply it before updating any PC. On the WholeFlow server: copy it to `/opt/wholeflow/migrations/`, then admin app → Settings → **Update all businesses**. Migrations are additive, so the old version keeps working against the new schema. Releases so far:

   | Version | Migration to apply | What it adds |
   |---|---|---|
   | 0.2.0 | `0001_init.sql`, `0002_mobile_app.sql` | shops, transactions, staff access |
   | 0.3.0 | `0003_purchasing.sql` | suppliers, stock items, purchase bills; background mode and autostart |
   | 0.4.0 | `0004`–`0007` (applied by the server to every business) | connect by reference key + activation code, WholeFlow account login, subscription pause, plan company limit, heartbeat |
   | 0.4.1 | none | local account and offline login removed: `set-password` is gone, every sign-in is checked by the server, and logins stored by older versions are deleted from `config.json` at start |
   | 0.5.0 | none | Supabase connection removed; only the WholeFlow server. A PC still set up with a cloud URL and service key counts as not connected until it connects with a reference key (see Case 2) |
   | 0.5.1 | none | new look for the PC's pages, matching the admin and phone apps (Material 3, side navigation) |
   | 0.6.0 | none (needs the WholeFlow app API on the server) | uploads go through the WholeFlow app API instead of the data API (PostgREST); purchase bills and their lines are saved in one step; the PC no longer manages mobile app logins (the owner's login comes from WholeFlow, staff are added in the Owner app) |

   Numbering restarted for the first production release on the fresh server (9 October 2026); the versions above were test releases:

   | Version | Migration to apply | What it adds |
   |---|---|---|
   | 0.1.0 | all (`0001`–`0009`; a new business gets them when it is created) | first production release: the same as test release 0.6.0 |

   Skipping a migration does not break the sync: shops and transactions still go through, and the new parts show a warning on the Cloud Sync page until the migration is applied.

**On each client PC** (in person or over AnyDesk / TeamViewer):

1. Copy the zip to the PC and extract it (right-click → *Extract All*). Run from the extracted folder, not from inside the zip.
2. Double-click **`Install-WholeFlow.cmd`** and accept the UAC prompt. It prints `Upgrading WholeFlow <old> -> <new>`, stops the service, waits until Windows releases the old exe, copies the new one to `C:\Program Files\WholeFlow`, points the service at it, starts it again and prints `status`.
3. Check the `status` output at the end: `Process: running as service, version <new>`. Within a few minutes each company shows a new *Last successful sync*.

The sync is down only for the few seconds of the restart; nothing is lost, because the next run picks up everything changed in Tally since the last one. If the release changes what is synced (0.3.0 adds purchases and stock), the first run after the update uploads that data in full, which takes about half a minute for a company like the sample one.

**By hand**, from an Administrator console, if the script cannot be used:

```powershell
cd "C:\Program Files\WholeFlow"
.\wholeflow.exe stop
Copy-Item "<extracted folder>\wholeflow.exe" . -Force   # retry after a few seconds if Windows says "in use"
.\wholeflow.exe install                                   # re-points and restarts the existing service
.\wholeflow.exe status
```

**PCs set up with logon autostart** (no Administrator): log in as that user, run `.\wholeflow.exe stop` in the program folder, overwrite `wholeflow.exe` with the new one, then `.\wholeflow.exe start`. The logon task keeps pointing at the same path.

**Rollback:** keep the previous release zip. Installing it the same way puts the old version back. Settings and data are untouched, and extra tables from a newer migration are simply not used by the older version.

Documentation:

- [../README.md](../README.md) — the whole project: server, admin app, phone apps, fresh setup
- [deploy/](deploy/README.md) — what to copy to a client PC; `Install-WholeFlow.cmd` installs/upgrades/removes the service
- [docs/SYNC_SETUP.md](docs/SYNC_SETUP.md) — developer setup runbook, Windows service and logon autostart installation
- [docs/SYNC_ARCHITECTURE.md](docs/SYNC_ARCHITECTURE.md) — how a run works, incremental sync by Tally `ALTERID`, retry/backoff, offline rules, security model
- [docs/DATABASE_SCHEMA.md](docs/DATABASE_SCHEMA.md) — database tables, RLS for owner/staff, example queries
- [db/migrations/0001_init.sql](db/migrations/0001_init.sql) — the schema
- [db/migrations/0002_mobile_app.sql](db/migrations/0002_mobile_app.sql), [0003_purchasing.sql](db/migrations/0003_purchasing.sql) — staff access; suppliers, stock items, purchase bills
- [STATUS.md](STATUS.md) — current project status

---

# Web app reference

## Demo business for Play reviewers

Google Play reviewers and closed-test testers sign in to a **demo business**
with invented data only: "Demo Distributors", 32 shops in fictional towns,
bills and payments from April to October 2026, stock, suppliers and purchase
bills, no phone numbers. The data comes from a fake TallyPrime
(`internal/syncer/demotally_test.go`), synced by a normal Tally PC app.

1. Admin app → **New business**: name `Demo Distributors`, short name `demo`,
   owner `Demo Owner` / `owner@example.com` (`example.com` can never be a real
   person's address). Keep the reference key, activation code and temporary
   password.
2. On a Linux or Mac computer, start the fake Tally and a PC app pointed at it
   (the PC app talks to the live server by default):
   ```bash
   touch /tmp/demo.stop
   WF_DEMO_TALLY=127.0.0.1:19000 WF_DEMO_TALLY_STOP=/tmp/demo.stop \
     go test ./internal/syncer -run TestDemoTally -timeout 12h -v &
   go build -o /tmp/wholeflow-demo ./cmd/server
   mkdir -p /tmp/wf-demo && cd /tmp/wf-demo && TALLY_HOST=127.0.0.1 TALLY_PORT=19000 \
     WHOLEFLOW_DATA_DIR=/tmp/wf-demo /tmp/wholeflow-demo run
   ```
3. Open http://127.0.0.1:8080, sign in with an installer account, Cloud Sync
   → reference key + activation code → tick **Demo Distributors** → **Sync now**.
4. Owner app: reference key, `owner@example.com`, temporary password → set the
   permanent password given to Google (Play Console → App content → App
   access). Add a staff login (`staff@example.com`, a site, a visit plan) and
   sign in with it once in the Staff app.
5. Stop both with Ctrl+C and `rm /tmp/demo.stop`. One sync is enough: the
   data stays on the server (the phones then say "Updated N days ago").

## TallyPrime setup

1. TallyPrime running with the company open.
2. Help (F1) > Settings > Connectivity > Client/Server configuration:
   *TallyPrime acts as* = **Server** (or Both), note the **Port**.
3. The app reads the port from `tally.ini` (`ServerPort=`) automatically; set
   `TALLY_PORT` in `.env` to override (see `.env.example`). The Tally Status page
   shows where the port came from and warns if they disagree.

## How the data is interpreted (verified on the sample company)

| Item | Source in Tally |
|---|---|
| Shops | Ledgers under **Sundry Debtors** incl. sub-groups (`SHOP_GROUPS`). The status page's "Inspect ledger groups" shows the group breakdown for a new company. |
| Suppliers | Ledgers under **Sundry Creditors** incl. sub-groups (`SUPPLIER_GROUPS`). Cr = we owe the supplier (payable), Dr = advance paid. Transaction summary grouped into purchases, payments, debit notes and other, reconciled like shops. |
| Purchases | Every voucher whose type derives from **Purchase** (filtered inside Tally with `$$IsPurchase`), with item lines (stock item, godown, billed qty, rate, discount, amount) and the accounting entries. Bill total = amount credited to the party ledger; taxable = sum of item lines; tax & other = the difference. Cancelled and optional vouchers are left out. Debit notes (purchase returns) are not in the register; they show on the supplier page. |
| Inventory | Stock items with group, unit, part no. (alias), opening and closing quantity, Tally valuation rate and closing value, reorder level. Status: in stock, low (at or below reorder level), out of stock, negative. The item total equals the sum of Tally's stock groups plus items directly under Primary (verified on the sample company: ₹32,94,711.54). |
| Current balance | Ledger `ClosingBalance`. Tally sign: negative = **Dr** (shop owes us), positive = **Cr** (advance / we owe). |
| Opening balance | Ledger `OpeningBalance` (at the start of the books). |
| Phone | `Ledger Phone/Mobile`; if empty, extracted from address lines like `PH 98xxxxxxxx` (marked "found in address"). |
| GSTIN / address / state / pincode | Legacy ledger fields, falling back to the newer date-wise GST/mailing details. |
| Area | **Not a Tally field** – derived from the town at the end of the ledger name (`PRINCE TYRES -- RAJAKKAD` → Rajakkad). Abbreviations such as `KPLY` stay as-is. |
| Transaction summary | All vouchers touching the ledger, grouped by base voucher type: Sales, Receipt, Credit Note (returns), everything else (adjustments). Optional/cancelled/post-dated vouchers are excluded. Every summary is **reconciled**: opening + movement must equal Tally's closing balance, otherwise the page warns. |

Sample company check: 323 shops, 153 with dues totalling ₹35,95,244.95 Dr,
27 in credit (₹1,76,499.68 Cr), net ₹34,18,745.27 Dr — identical to Tally's own
ledger totals; 13 sampled shops reconciled to the paisa.

## Data refresh

The shop list is pulled from Tally on first use and kept in memory; **Refresh from
Tally** re-pulls it (the "as of" time is always shown). The shop detail page and
its transactions are always read live. The supplier list, the purchase register
and the stock items are also pulled on first use and kept in memory per company;
**Refresh from Tally** drops them so they reload on the next visit. Supplier detail
pages are read live. The purchase register is one request of about 7.7 MB / 3 s for
~400 bills on the sample company. No local database yet.

## API

| | |
|---|---|
| `GET /api/tally/status` | connection, port source, hints, open companies |
| `GET /api/companies` | companies open in Tally (name, GUID, FY, books from, current period) |
| `POST /api/tally/refresh?company=` | re-pull shops from Tally |
| `GET /api/customers?company=&q=&field=all\|name\|phone\|area&type=dr\|cr\|zero&sort=name_asc\|name_desc\|balance_desc\|balance_asc\|area_asc&page=&pageSize=` | |
| `GET /api/customers/balances` | `[{id, customer, balance, balanceType}]` |
| `GET /api/customers/{id}` | one shop, live (id = Tally GUID) |
| `GET /api/customers/{id}/transactions` | summary + reconciliation |
| `GET /api/dashboard` · `GET /api/reports/outstanding` · `GET /api/ledgers` | |
| `GET /api/suppliers?q=&type=dr\|cr\|zero&sort=balance_desc\|balance_asc\|name_asc\|name_desc` | suppliers with payable / advance totals |
| `GET /api/suppliers/{id}` · `GET /api/suppliers/{id}/transactions` | one supplier live; summary + reconciliation |
| `GET /api/purchases?from=&to=&supplier=&item=&q=&page=&pageSize=` | register (bills without lines), totals, by-supplier totals; dates `YYYY-MM-DD`, inclusive |
| `GET /api/purchases/items?from=&to=&supplier=&q=` | quantity, amount, average and last rate per item |
| `GET /api/purchases/{id}` | one bill with item lines and accounting entries |
| `GET /api/inventory?q=&group=&status=available\|low\|zero\|negative&sort=name_asc\|value_desc\|qty_desc\|qty_asc\|group_asc&page=&pageSize=` | stock items, stock value and status counts |
| `GET /api/inventory/{id}` · `GET /api/inventory/{id}/purchases` | one item (id = Tally GUID or the item name); its purchase lines |
| `GET /api/export/{customers\|outstanding\|suppliers\|purchases\|purchase-lines\|purchase-items\|inventory}?format=csv\|xlsx` | same filters as the lists |

`company` may be omitted when exactly one company is open. Errors are
`{"error":{"code","message","details"}}` with codes `TALLY_UNREACHABLE` (503),
`TALLY_TIMEOUT` (504), `TALLY_ERROR` / `TALLY_INVALID_RESPONSE` (502),
`NO_COMPANY_SELECTED` (400), `COMPANY_NOT_FOUND` (409), `NOT_FOUND` (404).

## Logs

`logs/app.log`: every Tally request (time, request type, endpoint, HTTP status,
bytes, duration) and every error. Responses that fail to parse are saved to
`logs/raw-errors/`; with `TALLY_DEBUG_RAW=true` all responses go to `logs/raw/`.
These files contain accounting data – keep them local.

## Layout

```
cmd/server             the executable: web app + sync API + scheduler, CLI commands, Windows service wrapper
internal/config        .env + tally.ini port detection (shared)
internal/tally         TallyService: XML/TDL requests, parsing, balances, transactions, vouchers (ONLY place that knows Tally XML)
internal/api           web app REST API, snapshot, filters, exports
internal/export        CSV and .xlsx writers
internal/cloud         provider-neutral cloud contract + models;  cloud/hosted (uploads through the WholeFlow app API), cloud/wire (the upload format, shared with the server), cloud/memory (tests, dry run)
internal/syncer        settings, local state, transformer, engine, backoff, scheduler
internal/auth          login: PBKDF2 hashes, sessions, lockout
internal/secrets       DPAPI encryption of the PC key
internal/controlclient talks to the WholeFlow control service: activate, heartbeat, PC login
internal/admin         admin login (protects the whole app) + Cloud Sync API (/api/sync/*)
internal/logging       rotating structured log
db/migrations    SQL schema with Row Level Security
docs/                  setup, architecture, schema
web/static             frontend incl. the Cloud Sync page (embedded into the exe)
```

## Moving to the customer's TallyPrime Silver

Install as described in [Deploying on a client PC](#deploying-on-a-client-pc),
enable Server mode in TallyPrime, run `wholeflow.exe check`. Then open Tally Status →
Inspect ledger groups to confirm shops are under Sundry Debtors (adjust
`SHOP_GROUPS` if not). Note: a company with many years of vouchers will make the
shop *transaction summary* slower (it scans from the start of the books; about
2.7 s for ~5,900 vouchers here); raise `TALLY_TIMEOUT_SECONDS` if needed.
