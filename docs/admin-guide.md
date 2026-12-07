# EasyFTP admin guide

This guide is for the person who runs an EasyFTP portal day to day: the office administrator or IT contact at a construction company. It covers every page in the **Administration** section of the sidebar, what each setting does and its default, and short recipes for the jobs you will do most often. You do not need to be a developer. Installing the server and the command line are covered elsewhere; this guide stays in the web interface.

Contents:

- [Concepts](#concepts)
- [Who can do what](#who-can-do-what)
- [Signing in and step-up prompts](#signing-in-and-step-up-prompts)
- [Dashboard](#dashboard)
- [Clients](#clients)
- [Projects](#projects)
- [People](#people)
- [Shared links](#shared-links)
- [Audit log](#audit-log)
- [Settings](#settings)
- [Branding](#branding)
- [Client-created projects](#client-created-projects)
- [Common tasks](#common-tasks)
- [Where everything is recorded](#where-everything-is-recorded)

Related guides: [install.md](install.md) and [configuration.md](configuration.md) for the server side, [operations.md](operations.md) for upgrades and backups, [user-guide.md](user-guide.md) for what your clients and staff see, [windows-app.md](windows-app.md) for the desktop app, [security.md](security.md) for the security model, [api.md](api.md) for automation, and [troubleshooting.md](troubleshooting.md) when something goes wrong.

## Concepts

**Your company.** One construction company runs each portal. Your people are the **portal admin** (one account, with every permission) and **company staff** (accounts whose abilities come from a role you define).

**Clients.** A client is an outside organisation you share projects with: a developer, an owner, a school district, a homeowner. Each client has exactly one **client master** (the client's lead person), who invites and manages the client's other people. The other people at the client are **team members** (the sidebar shows them as "Member").

**Projects.** A project is one job with its own file space. Every project has a **primary client**, which organises it in lists and in the folder layout used by file-transfer apps. The primary client does not by itself give anyone access. Access comes only from grants.

**Access.** Four things decide what a person can do in a project:

- **Client access** (a client grant). You give a client access to a project with a permission level. This is the ceiling for everyone at that client. The client master can narrow it for each team member, never widen it.
- **Individual access.** You give one person access to a project, on top of any client access. Use it for a subcontractor, consultant or inspector.
- **Folder rules.** A rule narrows access below one folder, for example "Read only" for `02 Drawings/Superseded`. Rules can only take permissions away.
- **Permission levels** (access profiles). A level is a ready-made set of permissions:

| Level | What it allows |
|---|---|
| **Full access** | View, download, upload, replace files, create folders, rename, delete and copy |
| **Contributor** | Everything in Full access except delete |
| **Read only** | View and download |
| **Upload only** | Upload and create folders, without seeing or downloading anything (a drop box) |
| **Custom** | Exactly the boxes you tick: View, Download, Upload, Replace files, Create folders, Rename, Delete, Copy, Share |

Sharing links is controlled separately by **Can share links** on a grant. Anyone who can download may share unless you switch it off.

**Share links.** A link gives someone outside the portal a file or folder to download (a **Download link**), or a place to upload to without signing in (an **Upload request**). Links expire, can have passwords, and are always checked against the creator's current access. You can see and revoke all of them.

**Audit log.** Every sign-in, download, upload, deletion, permission change and setting change is recorded in a tamper-evident log. See [Audit log](#audit-log).

## Who can do what

| | Portal admin | Company staff | Client master | Client team member |
|---|---|---|---|---|
| Open the Administration pages | All | Only the pages their role allows | No | No |
| Create clients, projects, grants | Yes | If their role allows | No | No |
| Create a project for their own company | Yes (any client) | If their role allows | Yes, while the setting is on | No |
| Invite and manage the client's team | Yes | If their role allows | Own client only | No |
| Choose which projects a team member can use | Yes | If their role allows | Own client only, never above the client access | No |
| Security, protocols and HTTPS, audit settings, staff accounts and roles | Yes | Never | No | No |
| Other settings, branding, audit log, shared links | Yes | If their role allows | No | No |
| See the team's activity | Yes (audit log) | If allowed (audit log) | Own client's team, no IP addresses | Own activity only |
| Share links | Yes | Yes | If their access allows downloads and the client's sharing switch is on | Same |

The sidebar shows staff only the Administration pages their role allows. The Dashboard appears only when at least one other Administration page is available.

## Signing in and step-up prompts

Sign in with the username or email and password you were given. The account menu (your avatar, top right) has **Profile and password**, **Theme** (Light, Dark, System), **About** and **Sign out**. The same username and password work on the web and in file-transfer apps. There is no second factor.

Some changes are sensitive enough that the portal asks for your password again, even though you are signed in. A dialog titled **Confirm your password** says "This change needs your password again". Enter your password and **Confirm**, and the change continues. You are not asked again for five minutes.

You will see this prompt when you:

- save **Protocols and transport**, **Security and sessions** or **Audit settings**
- add, change or remove an address rule
- create, edit or delete a staff role, or change a staff member's role
- replace a client's master
- create, change or revoke a project access grant
- deactivate or delete a person, delete a client or a project, or purge a project's files
- release a quarantined file

If you cancel the prompt, the change is not made.

## Dashboard

**Dashboard** is the first Administration page. It refreshes every 30 seconds.

![Admin dashboard showing service status, audit trail, storage and live sessions](screenshots/admin-dashboard.png)

The status strip across the top has five parts:

| Part | What it tells you |
|---|---|
| **Services** | **All running**, or how many services are degraded or down, with their names. If email is not set up you also see **Email isn't set up** with a **Set up email** link. |
| **Audit trail** | **Verified**, **Not yet verified**, **Mismatch found**, **Verifying** or **Check failed**, plus the last signed checkpoint. See [Audit log](#audit-log). |
| **Storage** | Disk used and total, with a bar. The bar turns red when free space is below the floor you set in [Settings](#storage). |
| **Active sessions** | People signed in now, split by channel (Web, SFTP, FTPS, FTP, WebDAV, Share link). |
| **Transfers today** | Files and bytes moved today, and how many failed. |

Below it:

- **Live sessions** lists who is signed in, from where, and what they are doing. **End session** signs that person out of that channel straight away. Only people who manage security (the portal admin) see this list.
- **Needs attention** collects quarantined files, repeated failed sign-ins and expiring links, each with an **Open** button.
- **Storage by project** shows the five largest projects and their share of all project storage (trash, versions and quarantine included), with a warning when a project is at 90 percent of its quota.
- **Security events** lists the latest security changes, failed sign-ins and blocked or failed actions, with **Open audit log** for everything else.

The dashboard also has a dark theme, chosen from the account menu.

![Admin dashboard in the dark theme](screenshots/admin-dashboard-dark.png)

## Clients

**Clients** lists every client with its client master, number of people and projects, storage used, last activity and status. Search by client or person name, and filter by **Active**, **Invitation pending**, **Suspended** or **Archived**.

![Clients list with each client's master, people, projects and storage](screenshots/clients.png)

If a client's master has not accepted their invitation, a yellow banner at the top offers **Resend invitation**.

### Create a client

1. Click **New client**.
2. Enter the **Client name**. **Code (optional)** is a short identifier; it is generated from the name if you leave it empty. **Contact name (optional)** and **Contact email (optional)** are for your own records.
3. Under **Client master**, enter the **Master name**. This is the person who will manage the client's team.
4. Under **How will they sign in?** choose one:
   - **Email them an invitation.** Enter the **Master email**. The person gets an email with a link to choose their own password. This is the default when email is set up. It is disabled, with a note and a link to Settings, when email is not set up.
   - **Set a password now.** Use this when email is not set up, or when the person has no email address. Enter a **Username** (required if you give no email address) and a **Password** of at least 12 characters. **Generate** makes a strong random one and **Copy** copies it. Leave **Ask for a new password at their first web sign-in** on so they choose their own. This switch does not affect SFTP, FTPS or WebDAV sign-in. Give the username and password in person or by phone, not by email or chat. This is the default when email is not set up.
5. Under **File transfer apps**, tick the apps this client may use: **SFTP** (ticked by default when it is on), **FTPS**, **WebDAV** and **Plain FTP (not encrypted)**. Only apps that are switched on for the whole portal are listed. People can always use the website.
6. Click **Create client**. You land on the new client's page.

### The client page

Click a client's name. The header has **Edit**, **Suspend client** (or **Reactivate client**) and **Archive**. There are five tabs.

- **Overview.** **Contact** details (email, phone, created date, notes) and the **Client master** panel, with **Replace master** (or **Set master**). Replacing the master asks for your password, and lets you pick an existing active team member or someone new. The old master becomes an ordinary member. The page reminds you of the split of duties: the master invites and suspends the team and chooses which of the client's projects each member can use; you decide which projects the client has.
- **People.** Everyone at the client, their role (**Client master** or **Member**), project access, last active and status. **Add team member** works like creating a master (invitation or password). The row menu (the three dots) has **File-transfer access**, **Resend invitation**, **Suspend**, **Reactivate**, **Send password reset email**, **Set password** and **Unlock sign-in**. Actions that need email are disabled with the hint "Email not set up" when email is off.
- **Projects.** **Projects granted** to this client, with the **Access profile**, expiry and grant date. To change these, open the project's access page.
- **Protocols.** Two panels. **Protocols allowed** shows **Web** (always on) and switches for **SFTP**, **FTPS** and **WebDAV**. **Sharing** has two switches, **Share links** and **Upload requests**, which both start **On**. Turning **Share links** off stops everyone at this client from sending links. Changes save as soon as you flip a switch.
- **Activity.** A link to this client's events in the audit log.

### Suspend, reactivate, archive

- **Suspend client** signs everyone at the client out and stops them signing in. You can add a **Reason (optional)**. **Reactivate client** reverses it.
- **Archive** hides the client from active lists. Archived clients cannot sign in. Their files are kept.

## Projects

**Projects** lists every project with its primary client, who has access, size, file count, last activity and status. Search by name, and filter by **Active**, **Archived** or **Deleted**.

![Projects list with primary client, access, size and status](screenshots/projects.png)

If a client's master created the project, the **Primary client** cell shows a second line, **Created by** the person's name and the client's name. See [Client-created projects](#client-created-projects).

### Create a project

1. Click **New project**. You need at least one client first. The dialog links to **Clients** if there are none.
2. Enter the **Project name** and a **Project code**. The code is short and unique, for example `RCX-2026`.
3. Choose the **Client**. This is the primary client.
4. Optionally add a **Description** and a **Storage quota in GB** (leave empty for no quota).
5. **Allow share links in this project** is on by default. Turn it off for confidential projects.
6. Click **Create project**.

Creating a project does not give the client access. Next, open its access page and grant access (see below).

### The row menu

The three dots on each row open: **Open access**, **Open files**, **Edit project** (name, code, description, site address, client, quota), **Archive**, **Unarchive** and **Delete project**.

- **Archive** asks **What people see**: **Read only** (people can still open and download files) or **Hidden** (the project disappears for clients).
- **Unarchive** makes the project active again.
- **Delete project** asks you to type the project's name. It removes the project and its access. Files are kept until they are purged.

### Project access page

Click a project's name to open its access page. This is where you decide who can use it.

![Project access page with client access, individual access and folder rules](screenshots/project-access.png)

The header has **Open files**, **Edit project** and **Grant access**. The **Share links in this project** switch turns sharing on or off for the project; turning it off also disables existing links there.

- **Client access.** Click **Grant access**, choose **A client**, pick the client, an **Access profile**, an optional **Expires** date and whether it **Can share links**. Each row shows how many people it applies to. Use the pencil button to change it and the **Revoke** button to remove it. Revoking takes effect straight away, on every channel. A client's grant is the ceiling for everyone at the client.
- **Individual access.** Choose **One person** instead of a client. The person can be anyone with an account, such as a subcontractor you added as a client team member or a staff member without all-files access. It adds to any client access they already have.
- **Folder rules.** Click to add a rule with a **Folder path** (for example `02 Drawings/Superseded`), **Who it applies to** (**Everyone at a client**, **Client members, not the master**, **Everyone except company staff with full access**, or **One person or client**) and an **Effect**: **Hidden**, **Read only** or **Custom permissions**. A rule never gives more than the grant allows. Remove a rule to return to what each grant allows.
- **Check someone's access.** Pick a person and optionally a folder to see what they can and cannot do right now, and why. Use this before you tell a client "you should be able to see it".

## People

**People** has three tabs, depending on your role: **Company staff**, **Client users** and **Roles**.

![People list showing staff, roles, file access and protocol access](screenshots/people.png)

### Company staff

The portal admin is listed with a **Portal admin** badge. Each staff member shows their **Role**, **File access** (**All projects** or **Granted projects**), **Protocol access**, last active and status. Click **Add staff member**, enter a **Full name**, choose invitation or password as for clients, and pick a **Role**. You need at least one role first; the dialog offers **Create a role**.

The row menu has **File-transfer access**, **Change role**, **Resend invitation**, **Send password reset email**, **Set password**, **Unlock sign-in**, **Reactivate** and **Suspend**.

### Client users

Everyone at every client, with search by name or email and filters for status (**Active**, **Invitation pending**, **Suspended**, **Deactivated**) and client. A **Locked** badge marks someone whose sign-in is paused after too many failed attempts. The row menu is the same as on the client page. People invited by a client master appear here too.

### Roles

A role is a named set of permissions for staff. **New role** asks for a **Role name** and a list of **Capabilities**:

| Group | Capabilities you can give a role |
|---|---|
| Clients and people | **View clients**, **Manage clients**, **Manage client users** |
| Projects | **View all projects**, **Manage projects**, **Manage project access** |
| Files | **Access all files** (opens every project, including through file-transfer apps), **Manage all shares** |
| Audit | **View audit log**, **Export audit log**, **Verify audit log** |
| Settings | **Manage settings**, **Manage branding** |

Five more are shown with a lock and marked **Portal admin only**: **Manage staff**, **Manage security**, **Manage protocols**, **Audit settings** and **Transfer ownership**. They cannot be given to any role. A staff member without **Access all files** reaches files only through grants, exactly like a client.

### Accounts: reset, disable, unlock

| Goal | How |
|---|---|
| Reset a forgotten password | Row menu, **Send password reset email**. They get an email with a link to choose a new password; the old password keeps working until they do. Needs email set up and an active person with an email address. |
| Reset a password without email | Row menu, **Set password**. Enter a new password (12 characters or more, or **Generate**) and keep **Ask for a new password at their first web sign-in** on. You cannot set your own, or the portal admin's, password this way. Tell them the password in person or by phone. |
| Stop someone signing in | **Suspend**. They are signed out of every channel at once and cannot sign in until you choose **Reactivate**. Share links they created stop working. |
| Unlock someone | **Unlock sign-in** (on People and on the client page) after too many failed attempts. |
| Resend an invitation | **Resend invitation**. The earlier link stops working. |
| Allow or deny SFTP, FTPS, WebDAV | **File-transfer access**. For a client user, the most they can have is what is on for the client. For the portal admin and staff with **Access all files**, it is off by default, because a file-transfer app shows every project; turn it on only if intended. |

### Sessions

The **Live sessions** panel on the [Dashboard](#dashboard) lists everyone signed in. **End session** signs one person out on one channel immediately. For a lasting block, use **Suspend**. People manage their own sessions under **Profile and password**.

## Shared links

**Shared links** (under Administration) shows every link created in the portal, not just your own. Your own links are under **Shared links** in the first sidebar group. Filter by **Active**, **Expired**, **Revoked**, **Locked** or **Turned off**, or search by item or person.

Each row shows the item and its project, **Type** (**Download link** or **Upload request**), **Created by**, **Created**, **Expires** (or **Never**), **Password** (**Required** or **None**), **Downloads** and **Status**.

To stop a link, click **Revoke** and optionally enter a **Reason (optional)**. Anyone with the link loses access immediately. Revoked and expired rows have no button.

You can also stop sharing more broadly: turn **Share links** off for one project (its access page), for one client (its **Protocols** tab), or for the whole portal ([Settings, Sharing](#sharing)).

## Audit log

**Audit log** is the record of everything that happens in the portal.

![Audit log filtered by date, with the chain verified](screenshots/audit-log.png)

**Filters.** **Date** (last hour, 24 hours, 7 days, 30 days, or **Custom range…**), **Person**, **Client**, **Project**, **Event type**, **Channel** (Web, SFTP, FTPS, FTP, WebDAV, Share link, System), **Outcome** (Success, Failed, Denied, Partial), and a search box for a **file name or path**. The table shows **Time**, **Actor**, **Event**, **Target**, **Channel**, **IP** and **Outcome**. Click a row to open its details, including an **Integrity** tab with the hashes that chain it to its neighbours.

**Integrity.** The bar above the table shows **Chain verified**, **Not verified yet**, **Chain mismatch** or **Verification error**, with the latest signed checkpoint and the last verification time. Click **Verify now** (needs **Verify audit log**) to re-check the whole chain. A mismatch means a record was altered or removed, and the bar names the first bad sequence number. When the latest verification run finds a mismatch, every active administrator also gets an in-app notification and an email (once per run, within 24 hours). If the audit store is unhealthy, a red banner says the audit kill switch is on and that file and account actions are blocked until it recovers.

**Export.** The **Export** menu (needs **Export audit log**) downloads the current filter as **CSV**, **JSON lines** or a **Verifiable bundle (.zip)**. A bundle always covers the whole date range, so clear the other filters first.

Audit retention is set under [Audit settings](#audit-settings).

## Settings

**Settings** has a section list on the left. Staff see only the sections their role allows. Each section has **Save changes** at the bottom. If someone else changed the same settings while you were editing, a banner asks you to **Reload**, and your edits are discarded. A number outside its allowed range is rejected with a message on the row, and nothing is saved. Where a row says "Leave empty", empty means no limit.

Sections, in order: Protocols and transport, Security and sessions, Sharing, Virus scanning, Email, Uploads, Storage, Retention, Audit settings, Backups.

### Protocols and transport

Portal admin only. Saving asks for your password.

![Settings, Protocols and transport](screenshots/settings-protocols.png)

**Web address and encryption**

| Setting | What it does | Default |
|---|---|---|
| **Public web address** | The address people use. Used in links, invitation emails and connection instructions. Must start with `https://` unless encryption is off. | Set at install |
| **Encryption** | **Automatic HTTPS with Let's Encrypt** (recommended; needs ports 80 and 443 open to the internet), **Self-signed certificate** (people must trust it once in the browser), **No encryption (plain HTTP)** (local networks only; also needs `EASYFTP_ALLOW_INSECURE_HTTP=true` on the server) or **Behind your own reverse proxy**. A **Certificate** box shows validity and renewal. | Set at install |

**File transfer protocols.** These are the apps that can connect with a person's portal username and password.

| Setting | What it does | Default |
|---|---|---|
| **SFTP** | Encrypted transfer for WinSCP, FileZilla and scripts. Shows the **host key fingerprint** to give to users. | On, port 2022 |
| **FTPS** | FTP with explicit TLS. **Passive ports from** and **to** set the data port range. | On, port 21, passive ports 50000 to 50100 |
| **Plain FTP** | Sends passwords and files unencrypted. Turning it on is audited and shows a warning on every admin page. | Off, port 2121 |
| **WebDAV** | Map a project as a network drive. Shows the **WebDAV address**. | On |

Ports shown here are the ones the portal listens on; the ones reachable from outside depend on your server's port mapping (see [configuration.md](configuration.md#ports)). Two protocols cannot share a port.

After you save, a yellow banner may say **Changes are saved but not applied yet**. Run `easyftp apply` on the server to restart the listeners and certificates with the new settings (see [operations.md](operations.md)).

### Security and sessions

Portal admin only. Saving the first block asks for your password.

**Passwords and sign-in**

| Setting | What it does | Default | Allowed |
|---|---|---|---|
| **Minimum password length** | Characters. The 10,000 most common passwords are always refused. | 12 | 12 to 128 |
| **Failed attempts before sign-in pauses** | Wrong passwords before the pause. | 10 | 1 to 100 |
| **Count failed attempts over** | Minutes. | 15 | 1 to 1440 |
| **Pause sign-in for** | Minutes. Someone with the right password can be unlocked sooner from **People**. | 15 | 1 to 1440 |
| **Email people when they sign in from a new address** | Sends an alert email to the person. Needs email. People cannot turn it off for themselves; their **Notifications** page says your administrator decides. | On | |
| **Limit the admin area to allowed addresses** | Uses the address rules below. | Off | |
| **Limit file transfer apps to allowed addresses** | Uses the address rules below. | Off | |

**Address rules.** Add an **Address or range** (for example `203.0.113.0/24`), a **Rule** (**Allow** or **Block**), **Applies to** (**The admin area**, **File transfer apps** or **Both**) and an optional **Note**. **Allow** rules list the only addresses that may connect. **Block** rules always refuse an address. With no allow rules, only blocked addresses are refused. The portal refuses a rule that would lock you out from your current address.

**Session lifetimes**

| Setting | Default | Allowed |
|---|---|---|
| **Company staff, idle timeout** (minutes) | 30 | 5 to 1440 |
| **Company staff, maximum length** (hours) | 12 | 1 to 168 |
| **Client users, idle timeout** (hours) | 8 | 1 to 168 |
| **Client users, maximum length** (days) | 14 | 1 to 90 |

An idle timeout cannot be longer than the maximum length.

### Sharing

| Setting | What it does | Default |
|---|---|---|
| **Share links** | Turn off to stop all sharing, including links that already exist. | On |
| **Upload requests** | Let people collect files from outsiders without a sign-in. | On |
| **Links must expire** | Every link needs an expiry date. | Off |
| **Longest expiry** | Days, 1 to 3650. | 90 |
| **Links must have a password** | | Off |

Per-client and per-project switches sit under these; see [Clients](#clients) and [Projects](#projects).

### Virus scanning

Files are scanned with ClamAV on upload. A status box shows when virus definitions were last updated and whether ClamAV is **Running** or **Not reachable**.

| Setting | What it does | Default |
|---|---|---|
| **Scan uploads** | Switch scanning on. | On when ClamAV was enabled at install |
| **When to scan** | **Hold files until scanned** (not downloadable or shareable until clean) or **Scan in the background** (available at once, marked not scanned yet). Background scanning is recorded in the audit log. | Hold files until scanned |
| **Largest file to scan** | A size in MB or GB. Files larger than this are not scanned. Up to 2 GB. | 25 MB |
| **Files over that size** | **Skip the scan** or **Hold for review**. | Skip the scan |

Infected files are moved to quarantine, hidden from clients, and shown under **Needs attention** on the Dashboard.

### Email

The portal sends invitations, password resets and notifications through your SMTP server. Without it, use [passwords instead of invitations](#create-a-client).

| Setting | What it does | Default |
|---|---|---|
| **Send email** | Master switch. | Off |
| **SMTP server** | Host name of your mail server. Required when email is on. | Empty |
| **Port** | 1 to 65535. | 587 |
| **Encryption** | **STARTTLS**, **TLS** or **None**. | STARTTLS |
| **Username** | | Empty |
| **Password** | Never shown. Leave blank to keep the current password. | Not set |
| **From address** | Required when email is on. | Empty |
| **From name** | Up to 100 characters. | Empty |

Use **Send a test email to** with **Send test** to check it. It uses the saved settings, so click **Save changes** first.

### Uploads

| Setting | What it does | Default |
|---|---|---|
| **Largest file** | Leave empty for no limit. | No limit |
| **Upload chunk size** | MiB, 32 to 64. | 32 |
| **Uploads at once per person** | 1 to 32. | 4 |
| **Discard unfinished uploads after** | Hours, 1 to 720. | 24 |
| **When a name already exists** | **Ask**, **Replace**, **Keep both** or **Skip**. | Ask |
| **Blocked file types** | Comma separated, for example `exe, bat, js`. | Empty |
| **Only allow file types** | Comma separated. Leave empty to allow all. A type cannot be in both lists. | Empty |

### Storage

![Settings, Storage, including client project settings](screenshots/settings-storage.png)

| Setting | What it does | Default |
|---|---|---|
| **Stop uploads when free space falls below** | Percent of the disk, 0 to 100. | 5 |
| **Largest copy through a transfer app** | Biggest server-side copy an FTP or WebDAV app may request. | About 5 GB |
| **Allow overwriting without keeping a version** | | Off |
| **If the trash cannot be written** | **Refuse the delete**, or **Delete anyway and record it**. | Refuse the delete |
| **Download speed limit** | Megabits per second. Leave empty for no limit. | No limit |
| **Let client masters create projects** | The client master of each client can start a project for their own company. Team members cannot. | On |
| **Storage limit for projects clients create** | Applied to each new project a client creates. Leave empty for no limit. | No limit |

### Retention

| Setting | What it does | Default | Allowed |
|---|---|---|---|
| **Keep deleted files for** | Days in trash before purge. | 30 | 0 to 3650 |
| **Keep this many versions** | Per file. | 10 | 1 to 1000 |
| **Keep versions for** | Days. | 90 | 0 to 3650 |
| **Remove a version when** | **Either limit is passed** or **Both limits are passed**. | Either | |
| **Keep quarantined files for** | Days. | 30 | 1 to 3650 |

### Audit settings

Portal admin only. Saving asks for your password.

| Setting | What it does | Default | Allowed |
|---|---|---|---|
| **Keep audit records for** | Years. | 7 | 1 to 50 |
| **Keep searchable for** | Months. | 12 | 1 to 600 |

### Backups

| Setting | What it does | Default |
|---|---|---|
| **Scheduled backups** | | Off |
| **Schedule** | A five-field cron expression. | `30 2 * * *` (02:30 daily) |
| **Backups to keep** | 1 to 1000. | 7 |

The section also shows **Last successful backup**. Restoring is covered in [operations.md](operations.md).

## Branding

**Branding** controls how the portal looks to your clients on the sign-in page, in the portal and in email.

![Branding editor with live light and dark previews](screenshots/branding.png)

Staff need the **Manage branding** capability; without it the page shows "This page isn't available".

Sections:

- **Identity.** **Company name**.
- **Logo and favicon.** **Logo for light backgrounds** (SVG or PNG, any proportions), **Logo for dark backgrounds** (shown in the dark theme) and **Favicon** (square PNG or SVG, at least 64 by 64 px). Upload, replace or remove each.
- **Brand colour.** Enter a six-digit hex code such as `#E8590C`. The page shows how your colour is used in the light and dark themes and checks contrast. If a colour is too light or dark for text, buttons and links use a deeper or lighter shade automatically, and the page tells you which.
- **Sign-in page and email.** **Sign-in page tagline**, **Support email**, **Support phone** and **Email footer text**.

The **Preview** column shows the sign-in page and portal at reduced size, in **Both**, **Light** or **Dark**, before anything goes live. Clients choose their own theme from the account menu (Light, Dark or System), so check both.

Changes are a draft until you publish them. **Save draft** keeps your work private, **Discard draft** throws away unpublished changes and uploaded images, and **Publish** changes the sign-in page, the portal and email for everyone straight away. Publishing is recorded in the audit log.

## Client-created projects

By default, a client's master can start a project for their own company from **New project** (sidebar or Home). They enter a **Project name**, optional **Description** and **Site address**, and an optional **Project code**; if they leave the code empty one is generated from the client's code. The client is always the master's own company, and they are given **Full access** to it. Team members cannot create projects.

What you see as admin:

- In **Projects**, the **Primary client** cell shows **Created by** the person and client.
- The audit log records the creation, with the master as the actor.
- If you set **Storage limit for projects clients create**, each such project gets that quota. The free-space floor still applies.
- You can edit the project, change its code, change the client's access or archive it like any other.

To turn it off, go to **Settings**, **Storage**, switch off **Let client masters create projects** and **Save changes**. The **New project** button disappears for clients. Projects already created stay.

## Common tasks

### Onboard a new client

1. Check **Settings**, **Email** is working (or plan to set a password). See [Set up email](#set-up-email).
2. **Clients**, **New client**. Enter the name and the master's name, choose invitation or password, tick the file transfer apps, and **Create client**.
3. **Projects**, **New project** (or open an existing one). Choose the client as primary client.
4. Open the project, click **Grant access**, choose **A client**, pick the client and the **Access profile** (usually **Full access**), then **Grant access**. Confirm your password if asked.
5. Use **Check someone's access** to confirm the master can see the project.
6. Tell the master to sign in. They can invite their own team from **Team**.

### Give a subcontractor access to one folder

1. Make sure the subcontractor has an account. Add them as a team member of their company's client (**Clients**, the client, **Add team member**), or add the company as its own client.
2. Open the project's access page.
3. Under **Individual access** click **Grant access**, choose **One person**, pick them, choose **Read only** (or **Contributor**), set **Expires** if the work has an end date, and save.
4. Hide the rest of the project: under **Folder rules** click to add a rule for the folders they should not see. Set **Who it applies to** to **One person or client** and **Effect** to **Hidden**. Add one rule per folder to hide.
5. Run **Check someone's access** for that person and folder to verify.

Folder rules only narrow access, and individual access is added on top of client access. If the person's client already has the whole project, they will still see all of it. Keep the subcontractor's company out of the project's **Client access** list if they should see only one folder.

### Send a large drawing set by share link

1. Sign in, open the project's folder, and select the file or folder.
2. Choose **Share link**.
3. Pick **Download link**. Set **Expires** (for example **In 7 days**), turn on **Require a password** and enter one, and optionally **Notify me when someone downloads**.
4. Copy the link. It is shown only once. Send the password separately by phone or text.
5. To check on it later, open **Shared links** and look at **Downloads** and **Status**. **Revoke** it when done.

If **Settings**, **Sharing** requires an expiry or a password, you must set one. Before uploading a very large set to the portal, check **Largest file** under **Settings**, **Uploads**.

### Offboard a client or a person

A person:

1. **People**, find them, row menu, **Suspend**. They are signed out everywhere and links they created stop.
2. Revoke any individual access on project access pages, and check **Shared links** for links they created.
3. For client team members, the client master can also remove them from **Team**.

A client:

1. **Clients**, open the client, **Suspend client** to cut off everyone at once.
2. When you are sure, **Archive**. Their files are kept. For the project, open its access page and **Revoke** the client's grant, then **Archive** or **Delete project** if appropriate.
3. Check **Shared links** for links to the client's projects.

### Find who downloaded a file

1. **Audit log**.
2. Set **Date** to cover the period, and type part of the file name in **Search file name or path**.
3. Set **Event type** to a download event, or scan the **Event** column.
4. Read **Actor**, **Channel**, **IP** and **Outcome** for each row. Click a row for details.
5. For downloads through a share link, the **Channel** is **Share link**. For a longer record, use **Export**.

You can also filter by **Project** or **Client**.

### Set up email

1. **Settings**, **Email**.
2. Turn on **Send email** and enter the **SMTP server**, **Port**, **Encryption**, **Username** and **Password** from your mail provider, plus a **From address** and **From name**.
3. **Save changes**.
4. Enter your own address under **Send a test email to** and click **Send test**.
5. When it works, the Dashboard stops showing **Email isn't set up**, and invitations and password resets become available.

### Switch on HTTPS

1. **Settings**, **Protocols and transport**.
2. Set the **Public web address** to the `https://` address people use.
3. Under **Encryption** choose **Automatic HTTPS with Let's Encrypt** for a public address (ports 80 and 443 must reach the server), **Self-signed certificate** for an IP address or internal name, or **Behind your own reverse proxy**.
4. **Save changes** and confirm your password.
5. When the banner **Changes are saved but not applied yet** appears, run `easyftp apply` on the server. See [configuration.md](configuration.md) and [install.md](install.md) for ports, DNS and the server side.
6. Reload the portal at its new address. The red **Encryption is off** bar at the top should be gone.

## Where everything is recorded

Everything in this guide is recorded in the audit log: sign-ins and failures, file uploads, downloads and deletions, share link creation and use, grants and revocations, folder rule changes, account changes, suspensions, role changes, settings changes, branding publishes, exports and verification runs. Setting changes record the previous and new value. Records cannot be edited or deleted, and each is chained to the one before it so that tampering shows up as a mismatch.

Clients cannot see the admin audit log. A client master sees their own team's activity under **Activity**, without IP addresses, and team members see only their own.

For how the chain and checkpoints work, see [security.md](security.md). For automating exports, see [api.md](api.md).
