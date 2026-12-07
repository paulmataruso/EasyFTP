# Security policy

EasyFTP handles client files and credentials, so security reports are taken seriously.

## Reporting a vulnerability

Please **do not open a public issue**. Report privately via GitHub: **Security → Report a vulnerability** on this repository.

Include what you found, how to reproduce it, the version or commit, and the impact you expect. You'll get an acknowledgement within 5 working days and a plan or fix timeline after triage.

## Scope

In scope: the EasyFTP API, web app, SFTPGo integration (auth and action hooks), audit trail integrity, Docker deployment defaults, and the documentation's security guidance.

Vulnerabilities in SFTPGo itself should also go to the [SFTPGo project](https://github.com/drakkan/sftpgo/security).

## Supported versions

| Version | Security fixes |
|---|---|
| 1.0.x | Yes |

The latest minor release receives security fixes. See the [security overview](docs/security.md) for how EasyFTP protects accounts, files and the audit log, and for its known limitations.
