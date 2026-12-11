# Connect BOOX Tablets

Alexandria Server can stand in for the Onyx cloud. A companion app called **PowerSync** points a BOOX tablet's built-in Notes and NeoReader sync at your server, so your notebooks, folders and reading records land in your own library, in their native format. You browse them on the web, search them, recognize their handwriting, and send a few things back: books, text notes and Audio Note Minutes. Your tablets keep working the way they always have; they just sync somewhere you control.

![The BOOX Notebooks list](../images/boox-notebooks.png)

## What You Get

- **Notebooks and folders**, browsable on the web with read-only page previews drawn from the ink the server has received.
- **Reading records** from NeoReader: books, highlights, bookmarks and notes.
- **Tags** you add on the tablet with the lasso's Tag action. They're read-only here, but searching for a tag finds its pages even when the handwriting doesn't say it.
- **Book upload**: send books, comics and documents (EPUB, PDF, MOBI, CBZ, CBR and [more](#supported-formats)), or folders of them, to your tablets' native libraries. Tablets can [send their own books](#upload-from-a-tablet) to the server too.
- **Things sent to the tablet**: [Audio Note Minutes](minutes.md) and text notes arrive as ordinary BOOX text notebooks.
- **Handwriting recognition, search and note actions** on BOOX pages. See [Recognize Handwriting](recognition.md), [Search and Tags](search-and-tags.md) and [Note Actions](note-actions.md).

Browsing never changes your tablets. Only a handful of actions write back (renaming, moving or trashing notebooks, deleting numbered notebooks, uploading a book, refreshing reading data, sending a text note or minutes, and audio recovery), and each one tells you so before you confirm. Changes made through the [WebDAV book folder](#manage-books-from-a-file-manager-webdav) also write back, as a file manager's changes do.

## What You Need First

- A working server from [Install Alexandria Server](install.md), behind HTTPS ([Put It Behind HTTPS](https-proxy.md)). **BOOX sync requires a real `https://` public address**: PowerSync refuses plain HTTP, and there's no certificate bypass. `ALEXANDRIA_PUBLIC_URL` in `deploy/compose/.env` must be that address, with no path.
- Your reverse proxy must pass WebSocket upgrades and keep long-lived connections open (tablets hold a sync connection), and allow request bodies of at least 129 MiB (books go up to 128 MiB, page files up to 64 MiB). The Caddy example printed by `install.sh` does all three; see [Put Alexandria Behind HTTPS](https-proxy.md) for nginx and Nginx Proxy Manager.
- The optional BOOX services: Couchbase Server and Sync Gateway, which the `boox.yml` Compose override adds. Setup is below.
- The PowerSync app on each tablet.
- **No BOOX account needed.** Tablets that are signed out of BOOX get a library identity from Alexandria. If you do use a BOOX account, all tablets must use the same one: one library has one owner, and the tablets share it.

## Turn On the BOOX Services

Everything happens in `deploy/compose/`. The commands below use the `compose` helper from `common.sh`, which picks Docker or Podman and adds the BOOX files for you once BOOX is enabled. Running each one in `sh -c` keeps your `.env` secrets out of your interactive shell.

1. **Write the Sync Gateway startup file.** Put it somewhere private (for example a directory only root can read), and make the file itself readable by the container. Choose a Couchbase administrator name and a strong password; you'll use them in the next steps.

   ```json
   {
     "bootstrap": {
       "server": "couchbase://couchbase",
       "username": "CHOOSE_A_NAME",
       "password": "CHOOSE_A_STRONG_PASSWORD",
       "use_tls_server": false
     },
     "api": {
       "public_interface": "0.0.0.0:4984",
       "admin_interface": "0.0.0.0:4985",
       "admin_interface_authentication": true
     },
     "logging": { "redaction_level": "full" }
   }
   ```

2. **Add the BOOX settings to `.env`:**

   ```sh
   ALEXANDRIA_BOOX_ENABLED=true
   ALEXANDRIA_BOOX_GATEWAY_CONFIG=/absolute/path/to/boox-gateway.json
   ALEXANDRIA_BOOX_GATEWAY_USERNAME=CHOOSE_A_NAME
   ALEXANDRIA_BOOX_GATEWAY_PASSWORD=CHOOSE_A_STRONG_PASSWORD
   ```

   The Gateway username and password are what Alexandria uses to talk to Sync Gateway's admin interface, which checks them against Couchbase users. Using the same Couchbase administrator as in the startup file is the simplest choice. If you use bind-mounted storage (`ALEXANDRIA_DATA_DIR`), also set `ALEXANDRIA_COUCHBASE_DIR` to an existing, empty directory.

3. **Start Couchbase on its own:**

   ```sh
   sh -c '. ./common.sh; compose up -d couchbase'
   ```

4. **Set up the Couchbase cluster and its bucket.** Alexandria expects a bucket named `neocloud` (change it with `ALEXANDRIA_BOOX_DATABASE`). On a single host, it should have no replicas. With Couchbase's command-line tool:

   ```sh
   sh -c '. ./common.sh; compose exec couchbase couchbase-cli cluster-init -c 127.0.0.1 \
     --cluster-username CHOOSE_A_NAME --cluster-password CHOOSE_A_STRONG_PASSWORD \
     --services data --cluster-ramsize 1024'
   sh -c '. ./common.sh; compose exec couchbase couchbase-cli bucket-create -c 127.0.0.1 \
     -u CHOOSE_A_NAME -p CHOOSE_A_STRONG_PASSWORD \
     --bucket neocloud --bucket-type couchbase --bucket-ramsize 512 --bucket-replica 0'
   ```

   Wait until Couchbase answers before running them; right after `compose up` it refuses connections for up to a minute: `until curl -fs -o /dev/null http://127.0.0.1:18091/ui/index.html; do sleep 3; done`.

   **Couchbase's update check.** Couchbase's phone-home (`ph.couchbase.net`) lives in its web console's JavaScript, so it is your browser that contacts Couchbase, and only while the console is open. The server itself doesn't. The Community edition can't turn this off (`couchbase-cli setting-notification` is Enterprise-only, and the setting can't be changed over the REST API either). Nothing in this guide needs the console. If you open it anyway, block `ph.couchbase.net` in your browser or DNS first.

   Those commands put the password in your shell history. If you'd rather avoid that, use the Couchbase web console instead: it listens only on the server itself at `127.0.0.1:18091` (`ALEXANDRIA_BOOX_CB_ADMIN_PORT`), so reach it through an SSH tunnel.

5. **Start everything**, including Sync Gateway. The server waits until the Gateway is healthy.

   ```sh
   sh -c '. ./common.sh; compose up -d'
   ```

6. **Let Alexandria configure its Gateway database.** This is a one-time step for each library. It creates the database, turns off guest access, and installs this library's ownership checks. Normal startup never does it for you.

   ```sh
   sh -c '. ./common.sh; compose run --rm alexandria boox-configure'
   sh -c '. ./common.sh; compose restart alexandria'
   ```

   It's safe to run again on the same library. It refuses a Gateway database that belongs to a different library.

Sign in to the web app. The sidebar's **Sources** list now shows **BOOX** *via PowerSync*. If it doesn't, see Troubleshooting.

Neither Couchbase nor Sync Gateway gets a public port. Tablets only ever talk to Alexandria, which checks each device and forwards to the Gateway.

**Backups:** with BOOX turned on, `backup.sh` and `restore.sh` refuse to run, because Couchbase has to be backed up together with everything else. Use `backup-cold.sh`, which needs bind-mounted storage (`ALEXANDRIA_DATA_DIR` and `ALEXANDRIA_COUCHBASE_DIR`). It also saves the Gateway startup file. See [Install Alexandria Server](install.md).

## Connect Your First Tablet

1. Decide about the BOOX account. With none (the tablet signed out), Alexandria creates the library identity: nothing ties the library to BOOX. If the tablet is signed in, the library keeps that account's identity, so notes already linked to it keep their IDs. The first tablet decides, for good.
2. Install **PowerSync** on the tablet.
3. In the web app, open **Settings → Devices** and choose **Connect a BOOX**. The **Connect a BOOX** page shows your server's address and a pairing code.
4. The code is eight letters and digits, works **once**, and expires after **ten minutes**. Lowercase is fine. If it expires, choose **Create another code**. While the code is waiting the page checks for the tablet, and says when it has connected.
5. In PowerSync, enter the server address exactly as the page shows it, type the code, and follow PowerSync's prompts to connect.
6. In PowerSync, turn on notebook and reading sync to send content to the server.

Your existing BOOX library stays on the tablet. The first sync uploads it, so a large library takes a while: notebook records arrive first, then page files. Until a page's files arrive, its preview may be missing. That doesn't mean the page is blank.

## Add More Tablets

Repeat the same steps on each tablet, with a fresh code each time. Every tablet must be signed out of BOOX, or signed in to the same BOOX account as the first one. A tablet signed in to a *different* account is refused, and its code stays unused, so you can fix the sign-in and try again.

A tablet that has drifted from the others (for example one that kept syncing to the Onyx cloud) can bring conflicting copies of the same notebook. Alexandria follows the winner that the tablets' own sync picks, and that isn't always the most recent edit. The server keeps every version it has seen, but back up anything precious on that tablet first (a BOOX local backup or an export).

## Revoke a Tablet or Go Back to Onyx

These are two different things:

- **Revoke** (Settings → Devices → **Manage…** → **Revoke device**) cuts the tablet off from this server almost immediately. Its notes stay in your library. Revoking also closes that tablet's firmware and shop allowances, so it no longer keeps a door open in the [resolver](#optional-block-boox-with-alexandrias-resolver). The tablet isn't switched back to Onyx; it just can't sync anymore. To let it back in, connect it again with a new code.
- **Return to Onyx**: use **Restore** in PowerSync on the tablet. That switches its sync back to the Onyx cloud and doesn't need this server. Revoke it here afterward if you're done with it.

## What the Tablet Still Sends to BOOX

Out of the box, a tablet that connects through PowerSync no longer talks to BOOX's log host or its firmware and configuration host. Alexandria answers both itself:

- **Log host.** The tablet's log uploads go to `/api/v1/boox/log-sink` on your server. It answers every request with `204 No Content`, never reads the body, and stores nothing.
- **Data host** (firmware checks and device configuration). Requests go to `/api/v1/boox/data` on your server, which answers `404` to all of them except one (below). It records the method and path of each distinct request (never the query, the body or the tablet's address), up to 100 (a new path then replaces the one seen longest ago), and shows them in **Settings → Devices → BOOX privacy**. These deliberate `404`s don't appear in the server's "unknown request" log. That list tells you what the tablet asks for, so you can see what fails. A firmware check on the tablet shows a failure while this is in place.
- **Cloud accounts in the Library** (WebDAV, Nextcloud and the like). The Library won't add or open a cloud account until the data host hands it a list of cloud-storage app keys (`certificates/findByNameWithKey?name=cloudStorageV2`). Alexandria answers that one request itself, with an empty list, so no request goes to BOOX and no BOOX app key is involved. Every provider then uses the firmware's built-in defaults, which is all WebDAV needs. A provider that depends on BOOX's own keys from that list (Google Drive may) might not connect. The request carries no files and no account details: it only fetches that list.
- **The shop** (`push.boox.com`) points at the data host too (`/api/v1/boox/data/shop`), so the tablet no longer contacts BOOX's shop server. The BOOX shop doesn't work while connected to Alexandria.

Tablets that are already connected get the new hosts when you choose **Update server endpoints** in PowerSync, followed by a restart of the tablet.

**Upgrade the server before the app.** A new PowerSync refuses a server that still names BOOX's log host, so update Alexandria first and PowerSync second.

To allow firmware checks again, turn on **Allow BOOX firmware & device configuration** in PowerSync's **Manage connection**. That points the tablet's data host back at BOOX, so restart the tablet after switching. A firmware update needs both the switch on and BOOX's firmware hosts reachable (with the resolver below, the switch opens them for you).

## Optional: Block BOOX with Alexandria's Resolver

Alexandria can run a small DNS-over-TLS resolver. You point the tablet's Android **Private DNS** at it, and every lookup under `boox.com` gets "no such name", so BOOX's own apps can't phone home even where PowerSync can't change their settings. Everything else is forwarded unchanged to your upstream resolvers. The resolver doesn't log queries. It keeps only counters (total, blocked, and blocked per name, capped at 256 names), which show up in `/metrics` and under **Settings → Devices → BOOX privacy**, so you can see which BOOX names are still being looked up.

The default block list is `boox.com` and nothing else. Every BOOX hostname found in the traces so far (`push`, `en-data`, `en-lon`, `firmware`, `data`, `en-client`) sits under `boox.com`, and there's no evidence of other Onyx domains. Add more with `ALEXANDRIA_BOOX_RESOLVER_BLOCK` only when the counters show you a name that needs it.

### Server setup

1. Get a certificate that is valid for the resolver's hostname, for example `dns.example.com`, from a certificate authority the tablet trusts. Point that name at your server. Put the certificate and key in one directory the container can read, named `fullchain.pem` and `privkey.pem` (or set `ALEXANDRIA_BOOX_RESOLVER_CERT_NAME` and `ALEXANDRIA_BOOX_RESOLVER_KEY_NAME`).
2. Add the resolver settings to `.env`. The resolver needs BOOX enabled, so `ALEXANDRIA_BOOX_ENABLED=true` must already be there:

   ```sh
   ALEXANDRIA_BOOX_RESOLVER_ENABLED=true
   ALEXANDRIA_BOOX_RESOLVER_HOSTNAME=dns.example.com
   ALEXANDRIA_BOOX_RESOLVER_TLS_DIR=/absolute/path/to/directory-with-certificate
   ```

   Optional settings (the defaults are in the right-hand column of the table below):

   | Setting | Default | What it does |
   |---|---|---|
   | `ALEXANDRIA_BOOX_RESOLVER_HOST` and `_PORT` | `0.0.0.0` and `853` | Host address and port Compose publishes (inside the container it listens on `:8853`). Android Private DNS always connects to port 853 and has no setting for another port, so keep `853` on the address tablets reach. Change `_PORT` only if something in front of the server forwards 853 to it. |
   | `ALEXANDRIA_BOOX_RESOLVER_UPSTREAMS` | the server's system resolver | Comma-separated upstreams. Plain DNS is `9.9.9.9:53`. DNS-over-TLS is `tls://dns.quad9.net`. The resolver tries the upstream that answered last first, then the others in the order given, so a dead upstream doesn't slow every lookup. |
   | `ALEXANDRIA_BOOX_RESOLVER_BLOCK` | `boox.com` | Comma-separated domain suffixes to refuse. A list that leaves no suffix (for example just `.`) stops the server at startup, so the resolver never silently stops blocking. |
   | `ALEXANDRIA_BOOX_RESOLVER_FIRMWARE_ALLOW` | `en-data.boox.com`, `firmware.boox.com` | Names the firmware switch opens. |
   | `ALEXANDRIA_BOOX_RESOLVER_SHOP_ALLOW` | `push.boox.com` | Names the shop switch opens. |

   An empty value means "use the default". If you run Alexandria outside Compose, the same names set the server directly, with `ALEXANDRIA_BOOX_RESOLVER_LISTEN_ADDR` (default `:853`), `ALEXANDRIA_BOOX_RESOLVER_CERT_FILE` and `ALEXANDRIA_BOOX_RESOLVER_KEY_FILE`. The resolver runs only in the `gateway` and `all` roles.
3. Start it with `sh -c '. ./common.sh; compose up -d'`. A missing or unreadable certificate stops the server at startup. A renewed certificate is picked up within a minute of the file changing (checked once every 60 seconds), without a restart.
4. **Firewall port 853.** The resolver answers anyone who can reach it, and there are no per-client limits. If the server is on the public internet, allow the port only from your own networks, such as your home address or your VPN.

### Tablet setup

1. Install the PowerSync build that supports this (0.5.0 or later).
2. On a computer with the tablet attached, give PowerSync the permission to change Private DNS. This is a one-time step, and it can be undone by uninstalling the app:

   ```sh
   adb shell pm grant dev.aragonite.powersync.client android.permission.WRITE_SECURE_SETTINGS
   ```

   Without the grant, you can still set the same thing by hand: **Settings → Network → Private DNS → Private DNS provider hostname**, then enter the resolver's hostname.
3. In PowerSync's **Manage connection**, find **Block BOOX on this tablet**. The hostname field is filled in from the server when you enroll or update endpoints. Check it, and choose **Turn on blocker**.
4. Choose **Test blocker**. It checks that the tablet reaches your resolver and that BOOX names are refused.
5. If you want to use the BOOX shop, turn on **Allow BOOX shop**. It opens `push.boox.com` for as long as any of your tablets has the switch on. Turn it off when you're done.

The firmware switch only changes the server setting when the resolver isn't blocking BOOX. PowerSync says so: "BOOX is not blocked by this resolver. The firmware switch only changes the server setting."

### The risk, and how to get out

With Private DNS pointing at your resolver, **if the resolver is down, the tablet can't look up any name**, not just BOOX's. Keep the resolver as reliable as the server itself.

The way out is **Turn off blocker** in PowerSync's **Block BOOX on this tablet**. It works offline: it needs neither the server nor the network, because PowerSync saved the previous Private DNS setting before it changed anything and puts it back exactly. **Return to previous server** and **Suspend** restore Private DNS first, before anything else. If you change Private DNS by hand while the blocker is on, PowerSync never overwrites your choice, and warns you instead.

Turn the blocker off before uninstalling PowerSync. Uninstalling doesn't undo the setting, and a tablet left pointing at a resolver that isn't there has no DNS. If it happens anyway, undo it by hand: **Settings → Network → Private DNS → Off**, or from a computer:

```sh
adb shell settings put global private_dns_mode off
```

### Alternative: your own Pi-hole or AdGuard Home

You can use any DNS-over-TLS resolver as the Private DNS host, such as your own Pi-hole or AdGuard Home with a BOOX block rule. Then PowerSync's firmware switch can't open the firmware hosts, because Alexandria isn't the one answering: allow `en-data.boox.com` and `firmware.boox.com` in that resolver yourself when you want firmware checks.

## Install the Fork

Install the fork before enrolling with the official app. The PowerSync fork keeps the same application id as the official app, so the two can never be installed together. If the official app is already enrolled on a tablet, open it and use **Return to previous server** first, then uninstall it, and install the fork. The fork is signed with a different key, so it can't be installed over the official app anyway.

Keep `/sdcard/onyx_test_server` on the tablet, and keep PowerSync unfrozen: freezing it stops it from restoring the tablet.

## Test Without BOOX's Servers

This checks that a tablet can work with BOOX unreachable. Do it on a spare or well-backed-up tablet first.

1. Make a Notes backup.
2. Turn on the resolver on the server, as above.
3. Set Private DNS on the tablet by hand (**Settings → Network → Private DNS**), using the resolver's hostname.
4. Confirm that `*.boox.com` is blocked, for example with PowerSync's **Test blocker**, or by checking that the blocked counter under **Settings → Devices → BOOX privacy** grows.
5. Install the fork and enroll.
6. Confirm the connection and a sync.
7. Reboot the tablet and confirm again.

Two things are still unproven on real hardware: whether the BOOX sync service signs in and switches without ever fetching BOOX's cluster index, and whether its later automatic refreshes keep your custom entry while BOOX is unreachable. If the index can't be refreshed but the entry PowerSync wrote reads back identical, PowerSync carries on and notes `refresh unavailable, using written entry` in its journal.

## Everyday Use

### The BOOX Tabs

| Tab | What it's for |
|---|---|
| **Notebooks** | Every notebook and folder. Switch between **All notebooks** and **Folders**, filter by **Type** (handwritten, text, reading or other notes), sort, and find by title. Click a notebook to preview it beside the list; double-click it, or choose **Open**, to read it. **Deleted (n)** lists notebooks in the tablets' Trash. The Library's **More** menu has **Recognize this library…**, **Clean up numbered notebooks…**, **Notebook operations**, **Devices** and **+ Add source**. |
| **Books** | Your NeoReader library: **All books**, **Stored here** and **Metadata only**, as a selectable list or a bookshelf of covers, under figures that count and filter by reading status. Click a book to see its highlights and bookmarks beside the list; page and progress values remain as recorded by the tablet. **Book trash (n)** lists removed stored books. |
| **Tags** | Every lasso tag, with how many pages and notebooks use it. Click a tag to list its pages beside the list, or choose **Search for it**. |

Tablets are listed in **Settings → Devices** with their last upload; *Authorized* means the tablet may connect, not that everything has finished uploading. Revoked tablets are kept under **Revoked devices**. Maintenance and diagnostics are in **Settings → Operator tools**.

A page count shown as *500+* is a limit of the tablet's metadata. Open the notebook to see every page.

### The Notebook Viewer

![A BOOX notebook page in the viewer](../images/boox-notebook.png)

The header has **← Library** (back to the list with this notebook selected), a page box with
**Go**, **Page** / **All pages**, **Fit page** or **Actual size**, and **Page details**, which
opens or closes the drawer beside the page and remembers your choice. A filmstrip of every page
runs above the page; select one to jump there, or use the arrows beside the page or the ← and →
keys. **All pages** shows the whole notebook as a grid. The page is drawn on the server, so pen
textures are approximate. Text notebooks show their typed text in a substitute font.

The **Page details** drawer shows, when they apply:

- **Page text**: the recognized text with its date and model, **Recognize again** or
  **Recognize this page**, **Choose pages…** and a link to **Jobs**. Recognized BOOX text stays on
  the server and never changes your notebooks.
- **Note actions**: each ink color's state, the tasks and events made from the page, and
  **Find actions**. See [Note Actions](note-actions.md).
- **Tags** on this page and elsewhere in the notebook.
- **Audio note minutes**: **Summarize this note…** or **Open minutes**, with a note when the
  recordings, page text or tags changed after the minutes were written, then **Recordings on this
  page**, playable in the browser. See [Audio Note Minutes](minutes.md).
- **Download PDF** (every page as drawn here, up to 200 pages), **Rename…** and
  **Availability and actions**.
- **Source and History**: **Recover audio…** (repairs recordings hit by a known BOOX audio defect)
  and **Observed native versions**.

A deleted notebook shows a notice with **Restore**.

### The Notebook Preview

Select a notebook in **Library → Notebooks** to see, beside the list:

- Its first eight pages as small images. Choose one to open that page. The images are drawn once and kept; after you edit a notebook, the earlier images show while new ones are drawn.
- **Open**, plus **Rename…**, **Move…** and **Move to Trash…**, each opening a short form in place. Moving to Trash asks you to tick a box first.
- Its folder, how many pages are recognized, what the server holds for it (files, size, metadata versions, recognition jobs), and any change still queued for it.
- Its tags, and its Audio Note Minutes or recordings.

Changes are queued and sent to every tablet through native sync. The page says so and links to **View progress**. To change several notebooks at once, tick them: a bar appears with **Rename…**, **Move…** and **Move to Trash…**.

Deleted notebooks stay viewable under **Deleted (n)**. Viewing one doesn't restore it. Their preview offers **Restore** (to the original folder, or the notebook root if that folder is gone) and **Remove permanently…**, which deletes the notebook and everything the server holds for it once you tick the box. Tasks, events and minutes notes made from it stay.

### Browse and Upload Books

**Stored here** opens by default and includes books whose source file is present
in Alexandria's native BOOX storage (tagged **File here**). **Metadata only** shows books whose reading
records arrived without a source file; **All books** combines them. A cover,
device path, or sync flag alone does not mean the source file is stored here.
Your browser remembers the chosen view and bookshelf/list layout. Search, status
filters, folders, breadcrumbs, and pagination help narrow a larger library.

1. Open **Library → Books → Upload books…**.
2. Choose a destination, then **Choose files…** or **Choose folder…**. Select up
   to 1,000 files of a [supported format](#supported-formats), with a maximum of
   128 MiB each.
   You can also drop files or folders onto the box.
3. Review the selection: each file with its format, size and status. The
   selected top-level folder and its subfolders become native BOOX shelves.
   Matching names under the same parent reuse that shelf; if multiple shelves
   match, choose one. Empty folders and unsupported files are skipped. A file
   with the same name and size as a book already on its shelf is marked
   **Possibly already here**; it still uploads, and an identical book is never
   added twice.
4. Choose **Import books**. Two files transfer at a time. Each has its own status
   and retry; a failed file doesn't stop the others.

Keep the page open during transfers. Its address preserves the import, and
**Continue your last import** returns to it later. Reselect unfinished files or
the original folder to resume; accepted files aren't transferred again. Changed
files need a new import. The **Single-file upload** form works without
JavaScript, with the same destination choice. When everything is published,
**View in Library** opens Library → Books.

**Published** means available in native sync. Tablets with reading sync enabled
list the book and download its source when opened. Server storage does not prove
that a tablet has downloaded it. Folder relationships are native shelves; the
underlying source-object keys keep BOOX's canonical layout.

A book your tablets already know only through a cloud account (for example the Nextcloud
WebDAV account) is not duplicated: uploading it replaces that entry with a stored book
on the shelf you chose, carrying over its reading progress, highlights and bookmarks. The
file stays in the cloud service. If the tablets created more than one entry for the file,
the most recently read one's progress is kept and every entry's highlights move over.
A book a tablet imported from its own storage is still refused. Opening the same file
again from the tablet's cloud-account view brings its old entry back beside the stored
book, with its own progress; read from the stored copy, or remove the cloud one on the
tablet.

#### Supported Formats

The upload page, the folder importer and WebDAV accept the files the tablet's own
Library lists as books. Each is checked before it is stored, and a file that fails
is refused with a reason.

| Kind | Extensions | Checked for |
|---|---|---|
| Books | `epub`, `pdf`, `mobi`, `azw3`, `azw`, `prc`, `pdb`, `djvu`, `fb2`, `fbz`, `fb3`, `chm` | The format's own structure. Kindle DRM-protected books are refused, since BOOX cannot open them. |
| Comics | `cbz`, `cbr` | `cbz`: a zip with at least one page image. `cbr`: a RAR archive, or a zip with page images. A RAR archive named `.cbz` is refused, because the tablet would not open it; rename it to `.cbr`. |
| Documents | `doc`, `docx`, `rtf`, `odt`, `sxw`, `ppt`, `pps`, `pot`, `ppa`, `pptx`, `ppsx`, `pptm`, `ppsm`, `potx`, `potm`, `ppam` | The container each format uses. |
| Text and web pages | `txt`, `md`, `html`, `htm`, `xhtml`, `xml` | That the file is text. Web pages are always handed back as downloads, never shown as pages by this server. |
| Archives | `zip` | A zip of images opens as a comic on the tablet; other zips open in its text reader. |

Because text files, web pages and zips count as books, a readme or notes file
sitting beside your books in an imported folder is uploaded too. Check the
selection list before importing a mixed folder.

Comics and the formats beyond EPUB, PDF, MOBI and AZW3 were added from the
tablet software's own format list and have not yet been opened on a tablet from
this server. Whether NeoReader opens the newer RAR 5 kind of `cbr` is not known.

#### Upload from a Tablet

A tablet can send a book from its own storage to the server, so your other tablets
and the web Library get the file as well as the reading record:

- **One book**: in the tablet's Library, press and hold the book, open the **Sync**
  tab and tap **Upload source file**. The first tap only shows an explanation; tap
  again to upload.
- **Several books**: Library → **⋮** → **Bulk Management**, select the books, then
  **Upload**.

The tablet must be on Wi-Fi, with reading sync on for the tablet and for that book.
Books from the BOOX shop or a cloud-storage account can't be sent this way. Files
can be up to 128 MiB. The tablet has no format filter of its own, so anything its
Library shows can be sent. Once it arrives, the book shows **File here** in
Library → Books. This is the tablets' own feature (it works the same against
Onyx's cloud); the steps come from the tablet software and have not yet been
walked through on a tablet against this server.

Identical bytes reuse an existing upload, even under a different filename. A book
already on one shelf is not added to another: tablets keep each book on a single
shelf, so that file is blocked with a note to move the book instead. Uploads do not replace,
rename, restore, or automatically attach bytes to a metadata-only book with a
matching native fingerprint. A destination changed or removed during publication
blocks that file so it can be reviewed safely.

The figures above the list show New / In Progress / Finished / Not Reading counts for
the books the current tab, shelf and search select, plus your highlights and bookmarks.
Click a figure to list just those books; click it again to clear it. Sort by **Recently
opened** to see what you read last. The counts come from the native reading records
already received by Alexandria. BOOX's separate timed
statistics database/service is not imported, so this view does not invent daily
minutes, streaks, or completion dates.

A tablet works out a book's status each time its reader saves: **Finished** only while
the last page is showing, **In Progress** otherwise. So a book you opened once stays In
Progress, and a book you finished but later flipped back through drops out of Finished.
To count books your way, select one or more on the Reading page and choose **Mark as
finished** or **Mark as not reading** (for books you set aside or only glanced at);
**Remove mark** undoes it. A Finished mark holds even if a tablet opens the book again; a
Not Reading mark lapses as soon as one does, so a book you pick back up counts again. Marks work for
books whose file isn't stored here, and records the date you made it. Marks are kept by
Alexandria: tablets keep showing their own status.

If a book's ink or annotations look stale on a tablet, open the book's **Reading Details** and choose **Refresh received reading data**, then **Request refresh**. Then open the book on each tablet and accept Sync if prompted.

When an upload replaced a cloud-account entry (see above), the same page lists that
book's **Earlier copies**: the other entries your tablets keep for the file, with their
progress and when they were last read. **Use this reading position** moves the stored
book to that copy's page and keeps its own highlights, bookmarks and reader settings.
Open the book on each tablet and accept Sync; the Library shows the new progress after
that, in the tablet's own page count.

### Manage Stored Books

A stored book's preview offers **Download**, **Rename…**, **Move…** and **Move to Trash…**,
each opening a short form in place; moving to Trash asks you to tick a box first. Tick
several books for a bar with **Move…** and **Move to Trash…**. Changes are queued for
native sync, and the page links to **View progress**.
**Book trash** lists removed stored books, which you can download or restore onto a
shelf. Inside a shelf, **Upload to this shelf…** opens the upload page with that shelf
already chosen, and you can drop files or folders onto the upload box. These actions
follow the same rules as the WebDAV folder below: one shelf per book, names keep
their extension, and a tablet edit made in the meantime wins.

### Download a PDF with Your Handwriting

When you write on a stored PDF in NeoReader, its preview shows **Download with
handwriting** and how many pages carry ink. The download is a copy of the PDF with your
pen and highlighter strokes drawn on top as vector ink. The original pages are untouched,
so their text stays selectable and searchable.

The tablet can't do this itself for these books. NeoReader refuses "embed and export" for
any file in its sync folder ("this document does not support embedding and exporting"),
and every book that arrives through library sync lives there, including the ones you
upload to Alexandria. The server holds the same PDF and the same ink, so it draws them
together instead.

What's left out for now:
- Notes written in NeoReader's side panel, which have no place on the page.
- Typed text and drawn shapes such as lines and boxes. Only pen and highlighter strokes
  are drawn.

If the PDF was changed after you wrote on it, the ink names pages the new copy doesn't
have, and the download says so instead of guessing where it goes.

### Manage Books from a File Manager (WebDAV)

Your stored books are also a WebDAV folder at `https://<your server>/dav/books/`.
Connect with your Alexandria username and password: in Finder, **Go → Connect to
Server**; in Windows, **Map network drive**; or use rclone, Cyberduck, or any other
WebDAV client. Shelves are folders and books are files. Every change is written to
the tablets' native library, the same way the Library app would make it.

| In the file manager | On the tablets |
|---|---|
| Copy a book of a [supported format](#supported-formats) into a folder | Uploads the book onto that shelf |
| New folder, rename a folder, move a folder | Creates, renames, or moves the shelf |
| Delete a folder | Removes the shelf. Its books and non-empty subfolders move up one level, as on the tablet; no book is deleted. Books in a top-level folder become unshelved. Many file managers (pcmanfm and other GIO-based ones among them) delete a folder's contents first, though, which trashes those books; they can be restored from `.Trash`. |
| Move a book to another folder | Moves it to that shelf |
| Delete a book | Moves it to the trash |
| Move a book out of `.Trash` | Restores it |
| Rename a book | Changes its file name in the library. Its title is unchanged. |

- **Only stored books appear.** Metadata-only books, smart and cloud-account shelves,
  and books from other sources aren't shown and can't be changed here.
- **A book is on one shelf at a time**, as on the tablets, or on none, in which case
  it appears at the top level. Copying a book to another folder is refused: move it
  instead. Two items with the same name in one folder are shown as *Name (2)*; the
  suffix is only for display.
- **Uploads accept the [supported formats](#supported-formats) up to 128 MiB**, checked the same way as the upload page.
  Anything else is refused with a reason. Files your computer adds on its own
  (`._*`, `.DS_Store`, `Thumbs.db`, `desktop.ini`) are quietly discarded. Existing
  books are never overwritten. Bytes already in the library are refused under another
  name or in another folder; sending the same file to the same place again is fine.
- **`.Trash` is read-only.** Books there can be restored by moving them out. Removing
  one permanently isn't available over WebDAV.
- Changes reach the tablets on their next reading sync. A tablet edit made in the
  meantime wins; the server's change is then held back rather than overwriting it.

### Clean Up Numbered Notebooks

BOOX names new notebooks *Notebook-1*, *Notebook-2* and so on, and they pile up. **Notebooks → More → Clean up numbered notebooks…** (also in **Settings → Operator tools**) lists notebooks named exactly `Notebook-` plus digits, from every folder. A name with anything extra is left alone.

1. Review the list. It matches **names only** and never looks at the pages, so open anything you're unsure about. Everything starts checked; uncheck what you want to keep.
2. Tick **Delete the selected notebooks from this library and its synced BOOX devices.**
3. Choose **Delete selected notebooks**.

Opening the review deletes nothing. A review shows at most 200 matches; run another one when those finish. Progress survives closing the browser.

| State | Meaning |
|---|---|
| **Published** | The deletion reached the sync server. Each tablet applies it on its next sync. |
| Pending | Still queued. Retries automatically, and the page refreshes itself. **Cancel not yet published** stops these. |
| **Blocked** | The notebook changed after your review, so it was skipped. |
| **Superseded** | Someone edited it on a tablet after publication. |

The server keeps history, so cleanup doesn't free storage.

### Text Notes

[Audio Note Minutes](minutes.md) can be sent to your tablets as a text note named after the notebook with `_Minutes` on the end. To check that server-created notes reach your tablets, **Settings → Operator tools → Create a test text note** makes one in the folder you choose. Start a line with `# ` for a heading, or `- ` or `* ` for a bullet; `**Label:** text` starts a line in bold. Nothing existing is changed. Delete the test note on a tablet when you're done.

### The Notes App's Sync Button

With AutoSync on, the tablets sync on their own as you open and close notebooks. You don't need the cloud sync button in the Notes library. Tapping it makes the tablet re-send **every** notebook record, changed or not, retry earlier failures, and pull the whole tree back to check it. That's harmless here (the server ignores re-saves that change nothing, so recognition and search aren't touched), but it causes a couple of minutes of busywork.

It's worth a tap when a notebook seems stuck, when another tablet's new notebooks haven't shown up, or when a server-created text note appears but is empty.

## Reference: BOOX in Settings

| Where | What's there |
|---|---|
| **Settings → Devices** | The address tablets use, **Connect a BOOX**, each tablet's last upload, **Manage… → Revoke device**, and revoked tablets. |
| **Settings → Operator tools** | **Clean up numbered notebooks**, **Notebook operations**, **Deleted notebooks**, **Book trash**, the **BOOX record browser** (raw records with native IDs, revisions and history, filterable by **Record type**) and **Create a test text note**. |

The record browser is for investigating sync problems. You don't need it day to day.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| No **BOOX** source in the sidebar | The BOOX services aren't enabled, or the server started without the Gateway settings. | Check `ALEXANDRIA_BOOX_ENABLED=true` and the Gateway variables in `.env`, then `compose up -d`. |
| `compose up` stops with *Set the private Gateway startup file* (or another *Set …* message) | A required BOOX variable is missing from `.env`. | Add the variable it names. |
| The server never becomes ready after enabling BOOX | Sync Gateway isn't healthy, usually because Couchbase isn't initialized or the startup file is wrong or unreadable. | Check `compose logs sync-gateway`. Finish step 4 and check the file's credentials and permissions. |
| `boox-configure` says *BOOX requires an HTTPS public origin* | `ALEXANDRIA_PUBLIC_URL` isn't an `https://` address, or it has a path. | Fix it and run the command again. |
| `boox-configure` says the Gateway database *is not owned by this library* | That database was configured for another library. | Use a dedicated database: set a different `ALEXANDRIA_BOOX_DATABASE` (and create a bucket with that name). Don't reuse another library's. |
| PowerSync rejects the code | It was already used, or it's more than ten minutes old. | Choose **Create another code**. |
| PowerSync is refused even with a fresh code | The tablet is signed in to a different BOOX account from the library's. | Sign it in to the same account, or sign it out, and try again. The code stays valid until it expires. |
| PowerSync can't reach the server | The address isn't HTTPS with a trusted certificate, the proxy blocks WebSockets, or the tablet's network can't reach the server (some hotspots offer IPv6 routes that go nowhere). | Open the server address in the tablet's browser. Check your proxy's WebSocket and timeout settings. Try another network. |
| A page preview is missing | Its page files haven't arrived yet, or part of the page isn't supported by the renderer. | Wait for sync to finish. If it stays missing, tap the Notes sync button on the tablet that wrote it. |
| Another tablet's new notebooks don't show up on this one | The tablet hasn't pulled the latest tree. | Tap the Notes sync button. |
| An uploaded book doesn't appear on a tablet | Reading sync is off in PowerSync, or the tablet hasn't synced. | Turn on reading sync, and open the NeoReader library while online. |
| A test or minutes text note is listed but empty | The tablet has the record but not the content yet. | Tap the Notes sync button. |
| A revoked tablet still shows old content | Revoking stops syncing; it doesn't erase the tablet. | That's expected. Use **Restore** in PowerSync to return it to Onyx. |
