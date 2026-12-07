# EasyFTP for Windows

EasyFTP for Windows is a small app that shows your company's EasyFTP portal in its own window. You sign in the same way, see the same projects and use the same light and dark themes as in a browser. On top of that it can save downloads to a folder you choose and open drawings and documents in their Windows programs, sending your changes back to the portal when you save. This guide explains how to install it, what it does differently from a browser, and what to do when something does not work.

For everything else (finding files, uploading, sharing), see the [user guide](user-guide.md). Administrators: see [admin-guide.md](admin-guide.md) and [install.md](install.md).

Contents:

- [What it is](#what-it-is)
- [Download and install](#download-and-install)
- [First run](#first-run)
- [Downloads](#downloads)
- [Open in desktop app](#open-in-desktop-app)
- [Change portal](#change-portal)
- [About this app and updates](#about-this-app-and-updates)
- [Uninstall](#uninstall)
- [Privacy and security](#privacy-and-security)
- [Known limitations in 1.0.0](#known-limitations-in-100)
- [Getting help](#getting-help)

## What it is

- The portal in its own window and its own taskbar icon. The app remembers your window size and position and keeps you signed in between launches.
- The same sign-in, projects, permissions, themes and company branding as the web version. Nothing new to learn.
- It works on Windows 10 and Windows 11, 64-bit (x64).
- The installer is about 4 MB.
- It installs for your user only. You do not need administrator rights.
- It uses Microsoft WebView2, which is already part of current Windows. If your PC does not have it, the installer installs it for you.

Only one copy runs at a time. Starting it again brings the open window to the front.

## Download and install

You need a portal that has published the app. If you do not see the download below, ask your administrator.

1. Sign in to the portal in your browser.
2. Open the account menu (the round icon with your initials) and choose **Get the Windows app**. Or choose **Connect a drive or FTP app** and find the **EasyFTP for Windows** panel.
3. Choose **Download for Windows**.

![The EasyFTP for Windows panel on the Connect page](screenshots/connect-windows-app.png)

The panel shows the version, the file size and a checksum (SHA-256) that your IT team can use to check the download.

The installer is version 1.0.0 (`EasyFTP-Setup-1.0.0-x64.exe` on the server). The portal serves it under a name that identifies your portal, for example `EasyFTP-Setup--https--files.example.com.exe`. That is on purpose: the app reads its own file name to fill in your portal's address later, so you do not have to type it. If your browser renamed the file in some other way, the app may not know the address. That is fine, you will just type it once.

### The Windows warning

The installer is not code-signed yet, so Windows shows a warning the first time. It is safe to continue if you downloaded the file from your own portal.

1. Open the downloaded file.
2. If Windows says **Windows protected your PC**, choose **More info**.
3. Choose **Run anyway**.
4. Follow the installer. It takes a few seconds and starts the app.

Some antivirus programs are cautious about new programs that are not signed. If yours blocks the file, ask your IT team.

## First run

The first time you start the app it asks for your portal's address.

![The first-run page asking for the portal address](screenshots/desktop-first-run.png)

1. Check the address in **Portal address**. If you downloaded the installer from your portal, it is already filled in. If not, type it, for example `files.example.com`. Your administrator can tell you the address.
2. Choose **Connect**.
3. Sign in with the same username and password as in the browser.

The app checks that the address really is an EasyFTP portal. If it cannot reach it, it tells you. If you leave out `https://`, the app assumes it.

**Secure or not.** If the address starts with `http://` instead of `https://`, the page shows a warning that the connection is not secure, so anyone on the same network could read what you send. Continue only if your administrator told you to. An address with a self-signed certificate must be trusted on your PC, or Windows will refuse it. Ask your administrator, who can follow [troubleshooting.md](troubleshooting.md#windows-app).

**Several portals.** If you work for more than one company, you can use more than one portal. The first-run page lists **Your portals**. Choose one to connect to it, or choose **Forget** to remove it from the list. To switch, see [Change portal](#change-portal).

## Downloads

In the app, download buttons work as in the browser: **Download** for a file, **Download as zip** for a folder or several files. The difference is where the files go.

- The app does not ask where to save each time. It saves into one folder. By default this is `Downloads\EasyFTP` inside your user folder.
- If a file with that name is already there, the app keeps both and names the new one like `Plan (2).pdf`.
- When a download finishes, Windows shows a notification with the file name and the folder. If it fails, it says **Download failed**.

To change the folder, open the account menu and choose **Download folder…**. The window shows the current folder. Choose **Change…**, pick a folder, and the app remembers it.

## Open in desktop app

This is the main reason to use the app. You open a file in the Windows program that normally handles it (for example Acrobat, Word, Excel or AutoCAD), work in that program, and every time you save, the change goes back to the portal.

### How to use it

1. Find the file in the app. Open its ⋯ menu and choose **Open in desktop app**. You can also open the file's preview and choose **Open in desktop app** at the top.
2. The file opens in its program. EasyFTP shows "Opened on your PC. Saves go back to the portal."
3. Work and save as you normally do.
4. EasyFTP waits a moment after you save, then sends the file to the portal and shows **Saved to the portal**.

The button is not in a normal browser, only in the app. It also needs permission to download the file.

### Every save is a new version

Each save adds a new version of the file on the portal. Nothing is overwritten for good. Your colleagues can see the history, and you or they can bring back an older version from **Versions**. See [Preview files and versions](user-guide.md#preview-files-and-versions).

EasyFTP ignores the temporary and backup files that programs make while you work. If you save several times quickly, it sends the latest copy.

### Which files can be opened

For your safety, only documents, drawings, pictures and text files are opened this way:

pdf, dwg, dxf, dwf, rvt, ifc, docx, xlsx, pptx, doc, xls, ppt, rtf, odt, ods, txt, csv, jpg, jpeg, png, tif, tiff, heic

These are refused:

- Programs and installers, for example exe, msi, bat, cmd, ps1, vbs, js, lnk.
- Office files that contain macros: docm, xlsm, pptm and similar.
- AutoCAD AutoLISP files: lsp, fas, vlx.
- Files without an extension, and any type that is not on the list above, such as zip.

The reason is that a client or subcontractor may have uploaded the file, and programs and macros can harm your PC. If a file is refused, the app tells you. You can still **Download** it, check it, and open it yourself.

If Windows has no program for that type, the app says so. Install one, or download the file instead.

### Protected View in Office

Files opened this way are marked as having come from the internet, just like a file you downloaded in a browser. Word, Excel and PowerPoint therefore open them in **Protected View**. Choose **Enable Editing** in Office when you trust the file. Office also blocks macros from the internet.

### Read-only copies

To save changes back you need permission to download, upload and replace files in that project. If you do not have it, the app still opens the file, but as a read-only copy, and tells you: "Opened a read-only copy. Changes you make won't go back to the portal." Read-only copies are not listed under **Files open for editing**.

### If someone else changed the file

If a colleague saved a new version while you were editing, EasyFTP does not silently replace their work. A window says **This file changed on the portal** and offers two choices:

- **Save as a copy** keeps both. Your work is saved as a new file next to the original, named like `Plan (Dana's copy).dwg`, using your first name.
- **Replace their version** puts your file on top. Their version is not lost; it stays in the file's **Versions**.

### If you are offline or signed out

Saves are kept in a queue on your PC. If the connection drops or the portal is busy, EasyFTP keeps trying. If you are signed out, sign in to the portal in the app again and your changes are sent. If you quit with changes not yet sent, the app asks **Quit EasyFTP?**. Choosing **Quit anyway** keeps the changes on the PC and sends them the next time you start EasyFTP. They are not on the portal until then.

### Files open for editing

Open the account menu and choose **Files open for editing**. The window lists each file and what is happening with it, and refreshes by itself:

| Status | What it means |
|---|---|
| Open. Saves go back to the portal. | You have opened it. Nothing to do. |
| Saved (a time) | Your last save has reached the portal. |
| Uploading… | A save is on its way. |
| Being checked for viruses | The portal is scanning your new version. It is saved. |
| Someone else changed it: choose what to do | A conflict. See above. |
| Sign in again to finish saving | You were signed out. Sign in, then it sends. |
| Can't save: (reason) | The portal refused it. The reason is shown. Common reasons: the file was removed, the project was archived, your access changed, the file is too large, the type is not allowed, or the project is out of space. |

Each file has three buttons:

- **Retry** tries to send the save again now.
- **Save a copy as…** lets you save the file anywhere on your PC. Use this when a save cannot reach the portal and you want to keep your work.
- **Stop editing** ends the session and removes the temporary copy. It does not work while a save is still waiting to be sent. Retry it, or use **Save a copy as…**, first.

Your local copy is never deleted while a save has not reached the portal.

### Cleanup after 7 days

The temporary copies live under `%LOCALAPPDATA%\EasyFTP\edit`. When a file has had no changes for 7 days, and everything has been saved, EasyFTP removes it. You can also choose **Stop editing** at any time.

If a file is on an `http://` portal, the app asks first: **Open from an unsecured portal?**, naming the file. Choose **Open** only if you trust the network.

## Change portal

To use a different portal, open the account menu and choose **Change portal**, then confirm. You are signed out of this window and asked for another address on the first-run page. Files you already have open for editing keep saving to their own portal.

## About this app and updates

Open the account menu and choose **About this app**. It shows the app's version, the portal you are connected to and a warning if the portal is not on HTTPS.

If your portal has a newer version of the app, the same window shows **Update available: version (number)** with a **Download** button. The app only tells you. It never downloads or installs anything by itself. Choose **Download**, then run the file as in [Download and install](#download-and-install). The new version installs over the old one. You can also download it again from the portal's **Connect a drive or FTP app** page, but only in a browser; the panel is hidden inside the app.

The pages themselves (files, sharing, settings) are always the portal's own, so they update when your administrator updates the portal. You do not need to reinstall for that.

## Uninstall

1. Open Windows **Settings**, then **Apps**, then **Installed apps**.
2. Find **EasyFTP** and choose **Uninstall**.

No administrator rights are needed. Your files on the portal are not touched. Downloaded files in your download folder stay where they are.

## Privacy and security

- The app only talks to your portal. Other web links open in your normal browser, not in the app window.
- Only your portal's pages can use the app's extra abilities (opening files, choosing the download folder). The app does not let web pages read or run files on your PC.
- Files you open for editing are stored under `%LOCALAPPDATA%\EasyFTP\edit`, in your own Windows profile. Settings and the list of saves waiting to be sent are in `%LOCALAPPDATA%\EasyFTP`.
- Files keep their internet mark and are blocked from running programs or macros, as described above.
- It does not collect or send usage data. It contacts your portal and nothing else.
- If you use a shared PC, sign out in the app from the account menu, and choose **Stop editing** on files you no longer need.

## Known limitations in 1.0.0

- The download notification names the file and its folder but has no **Show in folder** button. Open the folder in File Explorer.
- If your connection drops while you are using the app, you may see a Windows error page instead of the portal. Reload the page, or close and reopen the app. If the portal cannot be reached when the app starts, you get the **Can't reach your portal** page with **Try again** and **Change portal**.
- The installer is not code-signed yet, so Windows shows the **Windows protected your PC** warning.
- There is no automatic update. The app only tells you when a newer version exists.

## Getting help

1. Ask your administrator. They can confirm the portal's address, tell you if the app is available and help with certificates.
2. Look in [troubleshooting.md](troubleshooting.md).
3. Say what you were doing and quote any message the app showed, for example the text in **Files open for editing**.
