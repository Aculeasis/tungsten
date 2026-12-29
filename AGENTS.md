# Tungsten

- **Backward compatibility is allowed only with the most recently published version (stable or beta).** Do not add compatibility code for intermediate, unreleased changes.
- **Never increase the version unless the user explicitly asks for a version increase.** Use the current project version for test builds.
- For local testing, update `dist\Tungsten\` in place and link directly to `dist\Tungsten\Tungsten.exe`. Create ZIPs, installers or versioned output folders only on explicit request.
- Work on Windows 11 x64 in PowerShell 7. Start with [README](README.md). Consult [architecture](docs/architecture.md) and [design decisions](docs/decisions.md) as needed.
- Use synthetic data. Keep secrets, profiles and personal details out of logs, fixtures and commits. Never run imported commands in tests.
- Only install or control services, load drivers, capture traffic or change system networking in an isolated disposable VM. Preserve the owner's connection.
- Use the remote Proxmox lab for VM tests when available (local runbook `.research/TUNGSTEN-VM.md`). Never shut down the Proxmox host. It cannot power itself back on after a normal shutdown and requires an on-site visit. Stop only the test VMs.
- Use original code and assets.
- Never modify README.md or README.ru.md unless explicitly requested.
- Keep both READMEs aligned when editing them.
- Follow the relevant [development checks](docs/development.md). For UI changes check both languages at 100%, 125% and 150%. Report standalone tests, builds, VM checks and any omissions separately.
- Preserve unrelated edits. Before committing check `git status --short`, `git diff --cached --stat` and `git diff --cached --check`. Push only on request.
