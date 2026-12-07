# Development material

Everything in this folder documents how EasyFTP was designed and built. None of it is needed to install, run or use EasyFTP; the product documentation is in [`docs/`](../docs/README.md).

| Folder or file | What it is |
|---|---|
| [`development.md`](development.md) | Building from source, local database, tests and code generation |
| [`architecture/`](architecture/overview.md) | Architecture: [overview](architecture/overview.md), [permissions](architecture/permissions.md), [database](architecture/database.md), [audit system](architecture/audit-system.md), [file transfer](architecture/file-transfer.md), [storage](architecture/storage.md), [security](architecture/security.md), [Docker deployment](architecture/docker-deployment.md), [backup and restore](architecture/backup-restore.md), [Windows app](architecture/desktop-app.md), [licensing](architecture/licensing.md), [SFTPGo assessment](architecture/sftpgo-assessment.md) and the original [implementation plan](architecture/implementation-plan.md) |
| [`DESIGN.md`](DESIGN.md), [`PRODUCT.md`](PRODUCT.md) | The design system and product context the web app was built to |
| [`design/`](design/README.md) | Information architecture, design tokens, component specs and the clickable HTML prototype |
| [`perf/`](perf/README.md) | Load tests (k6) and their results |

These documents were written while the product was being built. Where one disagrees with the code, the code is right.

To view the design prototype:

```sh
python3 -m http.server 8000 --directory dev/design/prototype
# open http://localhost:8000
```

The SFTPGo integration study (experiments, scripts and findings) that the architecture notes cite was removed after 1.0.0; it is preserved in the [v1.0.0 tag](https://github.com/paulmataruso/EasyFTP/tree/v1.0.0/dev/research/sftpgo-spike).
