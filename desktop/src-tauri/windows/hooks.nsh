; SPDX-License-Identifier: AGPL-3.0-only
; After install, leave the installer's own file name as a hint for the first-run page. The portal's download
; link names the installer after the portal (EasyFTP-Setup--http--192.168.1.50.exe); the app parses it.
; $EXEFILE is the installer's file name without its directory. Per-user install: $LOCALAPPDATA is the user's.
!macro NSIS_HOOK_POSTINSTALL
  CreateDirectory "$LOCALAPPDATA\EasyFTP"
  FileOpen $0 "$LOCALAPPDATA\EasyFTP\installer-hint.txt" w
  FileWrite $0 "$EXEFILE"
  FileClose $0
!macroend
