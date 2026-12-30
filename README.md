<div align="center">

<img src="site/logo.svg" alt="Agent Deck logo" width="96">

# Agent Deck

**Run many AI agent harnesses side by side, jump between them, and hand work from one to another.**

[![Latest Release](https://img.shields.io/github/v/release/asheshgoplani/agent-deck?style=flat-square&color=e0af68)](https://github.com/asheshgoplani/agent-deck/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-9ece6a?style=flat-square)](LICENSE)
[![Platform](https://img.shields.io/badge/macOS%20%7C%20Linux%20%7C%20WSL-7aa2f7?style=flat-square)](docs/guide/install.md)

[Install](#install) · [Quick start](#quick-start) · [Harnesses](#supported-harnesses) · [Docs](#docs) · [Changelog](CHANGELOG.md) · [Discord](https://discord.gg/e4xSs6NBN8)

</div>

> **kickinrad fork:** This repository packages a maintained fork of
> [asheshgoplani/agent-deck](https://github.com/asheshgoplani/agent-deck). Each release is an
> upstream release plus the fork's patches, tagged `v<upstream>-kickinrad.<n>` and published as
> a GitHub pre-release. Install it with mise (see [Install](#install)).
>
> **Releasing the fork:** merge upstream's `main` into a branch, resolve it, and
> bring it into `stack` through a pull request. Tag that commit `v<upstream>-kickinrad.<n>` and push the tag.
> When GitHub Actions runs on the fork, the tag push builds and publishes the release. Otherwise
> run `make release-local` on the tagged commit: it runs `scripts/fork-gate.sh` (static checks and
> plain `go test` on the packages changed since the last fork tag), builds with GoReleaser and
> publishes a pre-release with `gh release create`.

<p align="center">
  <img src="docs/images/readme/hero.gif" alt="Demo: eight sessions on one project, each a different harness (Claude Code, Codex, OpenCode, Gemini CLI, Kimi, Pi, Antigravity and a shell). The cursor moves through them while the preview shows each live agent, then agent-deck session send gives the waiting Gemini review session a task and it starts reviewing" width="900">
</p>

Agent Deck is a research preview for orchestrating agent harnesses: Claude Code, Codex, Gemini CLI, Antigravity, OpenCode, Kimi, Pi and more, each in its own tmux session, all in one list. You can switch between them in a keypress and let them pass work to each other. It is a single Go binary with a terminal UI, a CLI and a web UI.

## What you can do with it

- **Run several harnesses on one project.** Claude Code plans, Codex builds, Gemini CLI reviews, each in its own session with its own live status: running, waiting for you, idle or error.
- **Jump between them.** Arrow keys move through the list and the preview shows the live agent. `Enter` attaches, `Ctrl+Q` comes back.
- **Hand work from one to another.** `agent-deck session send <session> "..."` types a message into any running session, so one agent (or you) can pass a task to another. `agent-deck session handoff` builds a prompt that carries a Claude conversation into a fresh Codex session.
- **Let agents start agents.** An agent can run `agent-deck launch` to start a new session and `agent-deck session output` to read its last answer.
- **Fork a conversation** to try another direction (Claude Code, Codex, OpenCode, Pi, Antigravity and Oh My Pi).
- **Run a conductor.** A long-running agent watches your other sessions and reports through Telegram, Slack, Discord or Mattermost.
- **Reach other machines and your phone.** `agent-deck remote add` puts an SSH host's sessions next to your local ones; `agent-deck web` serves them all in a browser, with an optional phone layout.
- **Give each session its own setup.** Git worktrees, MCP servers and skills per session, from a picker.

<p align="center">
  <img src="docs/images/readme/web.png" alt="The web UI: the session list on the left and a waiting Claude Code session's live terminal showing a permission prompt" width="640">
  &nbsp;
  <img src="docs/images/readme/phone.png" alt="The phone layout: sessions grouped by project, each marked running or waiting for you" width="180">
</p>

## Supported harnesses

Pick one with `-c` (for example `agent-deck launch . -c codex`) or from the new-session dialog (`n`). Where a harness has hooks, agent-deck reads status from them; otherwise it reads the screen.

| Harness | `-c` | Live status from | Resumes its conversation on restart |
|---|---|---|---|
| Claude Code | `claude` | hooks, screen | yes |
| Codex | `codex` | notify hook, screen | yes |
| Gemini CLI | `gemini` | hooks, screen | yes |
| Antigravity CLI | `antigravity` | screen | yes |
| OpenCode | `opencode` | screen | yes |
| Kimi Code | `kimi` | hooks, screen | yes |
| Pi | `pi` | hooks (extension), screen | yes |
| Oh My Pi | `omp` | screen | yes |
| Hermes Agent | `hermes` | hooks, screen | yes |
| Copilot CLI | `copilot` | screen | no |
| Cursor Agent | `cursor` | hooks, screen | last chat in the folder |
| Muse | `muse` | screen | newest chat in the folder |
| DeepSeek Harness | `deepseek` | screen | if `[deepseek].resume_flag` is set |
| Crush | `crush` | screen | no |
| Devin CLI | `devin` | screen | yes |
| Shell | `shell` | prompt | no |
| Any other CLI | `[tools.<name>]` in config | your patterns | if you set `resume_flag` |

Details per harness: [Tools, costs and quotas](docs/guide/tools.md).

## Install

Works on macOS, Linux and Windows (WSL). On Windows, [install WSL](https://learn.microsoft.com/en-us/windows/wsl/install) first, then run the command below inside WSL, not in PowerShell or Command Prompt. Needs tmux; the script offers to install it.

This maintained fork is distributed through mise. Fork releases are GitHub
pre-releases, so track them with `prerelease = true`:

```toml
[tools]
"github:kickinrad/agent-deck" = { version = "latest", prerelease = true }
```

Then run: `agent-deck`. Do not use the upstream installer, Homebrew tap, or
`go install ...@latest`; each can replace the reviewed fork with upstream.

This fork is updated only through mise. Do not run `agent-deck update`,
install update timers, or use Homebrew to update it. In host configuration,
disable native automatic checks, installation, and restart so mise owns
updates:

```toml
[updates]
check_enabled = false
auto_install = false
auto_restart = false
auto_update_remotes = false
```

The fork updater targets `kickinrad/agent-deck`; these settings ensure one
reviewed version serves the CLI, web, and notifier.

Uninstall and shell completion: [Install and update](docs/guide/install.md).
Skip its install and update commands, which fetch upstream builds.

## Quick start

```bash
cd ~/code/my-project              # any project folder
agent-deck launch . -c claude     # start a Claude Code session here (or -c codex, -c gemini, ...)
agent-deck                        # open the deck: pick a session, press Enter
```

Inside the deck: `Enter` attaches, `Ctrl+Q` detaches, `n` starts a new session, `/` searches, `?` opens help (`Tab` there lists every key). `Alt+W` gives a short tour, `Alt+N` shows what is new.

To use it from a browser or a phone, run `agent-deck web` and open the `http://127.0.0.1:8420/?token=...` link it prints; the browser then stays signed in. More: [Quick start and keys](docs/guide/quick-start.md), [Remote machines and the web UI](docs/guide/remote-and-web.md).

## Research preview: you secure your setup

Agent Deck is a research preview, provided as is under the [MIT License](LICENSE). It runs your agents with your permissions on your machines. You are responsible for securing your own environment: the web UI's tokens, anything you expose through Tailscale, Funnel or a reverse proxy, the SSH hosts you add as remotes, and the bot tokens a conductor uses. Read [Security](docs/guide/security.md) before you open the web UI beyond `127.0.0.1`. To report a vulnerability, follow [SECURITY.md](SECURITY.md).

## Docs

- [Guide index](docs/guide/README.md): every guide and reference in one list
- [Sessions, groups and config](docs/guide/sessions.md): MCP and skills managers, groups, search, forking, archive
- [Worktrees and sandboxes](docs/guide/worktrees.md): git worktrees, Docker sandbox
- [Conductor and watchers](docs/guide/conductor.md): run a fleet from your phone
- [Tools, costs and quotas](docs/guide/tools.md): supported agents, custom tools, cost dashboard
- [Connect an assistant](docs/assistants/README.md): let Hermes, OpenClaw, Claude, ChatGPT or a bot see your sessions with a read-only token
- [FAQ](docs/guide/faq.md) · [CLI reference](skills/agent-deck/references/cli-reference.md) · [Config reference](skills/agent-deck/references/config-reference.md) · [Troubleshooting](skills/agent-deck/references/troubleshooting.md)

## Feedback and contributing

- Questions and ideas: [Discord](https://discord.gg/e4xSs6NBN8) or [Discussions](https://github.com/asheshgoplani/agent-deck/discussions). For general feedback, `agent-deck feedback` shows you the text, then opens its own discussion in the [Feedback category](https://github.com/asheshgoplani/agent-deck/discussions/categories/feedback).
- Bugs: `agent-deck feedback bug`, or `Z` in the deck, or the [issue form](https://github.com/asheshgoplani/agent-deck/issues/new/choose).
- Contributing: [CONTRIBUTING.md](CONTRIBUTING.md) and [Contributing and development](docs/guide/contributing.md). Thanks to everyone who has sent a fix; many releases ship community PRs.

## License

MIT, see [LICENSE](LICENSE). Built with [Bubble Tea](https://github.com/charmbracelet/bubbletea) and [tmux](https://github.com/tmux/tmux).

[![Star History Chart](https://api.star-history.com/svg?repos=asheshgoplani/agent-deck&type=Date)](https://star-history.com/#asheshgoplani/agent-deck&Date)
