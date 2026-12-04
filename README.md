# Ag3nt47 Project Installer

Open the launcher, wait for GitHub discovery, and select **Install all projects**. The dashboard opens in your default browser and talks to the installer over a loopback connection. It stays available while downloads are running. Select **Exit** when finished.

| Platform | Open |
| --- | --- |
| Windows x64 | `Ag3nt47-Project-Installer-Windows-x64.exe` |
| macOS | Extract the ZIP for your Mac, then open `Ag3nt47 Project Installer.app`. |
| Linux x86-64 | Extract the tar.gz and open the launcher from your file manager, or run the extracted executable. |

The builds are unsigned. Windows SmartScreen or macOS Gatekeeper may show a prompt. Verify the release checksum before opening a downloaded file.

The installer lists public repositories owned by `Ag3nt47`, including newly published repositories. It uses the latest stable GitHub release when it recognizes an asset for your platform. Each card tracks download and installation separately. Byte counts and archive processing drive percentages. Native operations without progress telemetry show a spinning ring until they exit.

Windows setup executables use their native silent setup and create their usual Start menu entries. Portable apps, macOS app bundles, and source files go into the project folder displayed in the dashboard. **Files ready** means the project files downloaded successfully. Open the repository link for that project's setup instructions. Optional macOS support packages are enabled by the parent apps. Existing project versions are reused, and new stable release versions get separate folders.

Private repositories, source builds, application-specific credentials, system services, and optional add-on activation require their own setup. New repos use source download until a release recipe is added. Project downloads require internet access and are subject to GitHub API limits.

The UI uses the Optimus Cyber palette, 190-star spiral, 240 ms entry reveal, and color-changing activity rings adapted from the [Optimus UI Design Bundle](https://github.com/Ag3nt47/UI-Design-Bundle/tree/main/projects/optimus). The browser implements these effects, including the user's reduced-motion preference.

## Build

Use Go 1.25 or later, then run `go build -trimpath .`. To cross-build Windows x64 with no console window, set `GOOS=windows`, `GOARCH=amd64`, and `CGO_ENABLED=0`, then run `go build -trimpath -ldflags="-H=windowsgui" -o Ag3nt47-Project-Installer-Windows-x64.exe .`.
