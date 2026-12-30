<p align="center">
  <img src="build/appicon.png" width="128" alt="The Docent app icon">
</p>

# Docent

[![CI](https://github.com/primandproper/docent/actions/workflows/ci.yaml/badge.svg)](https://github.com/primandproper/docent/actions/workflows/ci.yaml)
[![Release](https://img.shields.io/github/v/release/primandproper/docent)](https://github.com/primandproper/docent/releases/latest)

A native macOS app for walking guided tours of code: a narrative on one side, the code it is about on the other, and
a map of the system showing where you are. A tour can cross several repos, and Docent tells you when the code has
moved on since the tour was written.

Tours are [CodeTour](https://github.com/microsoft/codetour)-compatible `.tour` files. Docent reads them unchanged and
adds optional extension fields on top. The full design is in [docs/design.md](docs/design.md).

![A tour open in Docent: the steps on the left, the code of the current step in the middle, and the system map above the step's narrative on the right](docs/screenshots/tour.png)

## Install

With [Homebrew](https://brew.sh), on macOS 12 or later (Apple silicon or Intel):

```sh
brew install --cask primandproper/tap/docent
```

That installs `Docent.app` and puts the `docent` command on your path: they are the same binary.

To update:

```sh
brew update && brew upgrade --cask docent
```

To remove it:

```sh
brew uninstall --cask docent         # add --zap to also delete its config and logs
```

Or download the signed, notarized app from the
[latest release](https://github.com/primandproper/docent/releases/latest).

## Quick start

```sh
cd ~/work/some-repo
docent .                  # open the tours in this folder
docent new first-tour     # or scaffold one: a tour, a map and a folder for step bodies
docent validate --strict  # check it against the schema and the code
```

In the app, `j` and `k` move between steps, `/` searches the tours, `g` goes to a step by number, and `m` shows or
hides the system map.

To have an agent write a tour, give it `docent guide`: the authoring guide, written for an agent to follow. `skill/`
has the same guide as an agent skill, and an `AGENTS.md` snippet.

## What it does

- **Walks tours across repos.** A tour names repos by git remote; Docent finds each checkout through `docent.json`,
  a sibling folder, or its origin URL, and offers the clone command for any that are missing.
- **Reads code at a ref, not your checkout.** A branch is tracked at its tip as of your last fetch; a tag or commit
  is pinned. A toggle reads the working tree instead.
- **Tracks drift.** Each repo is stamped with the commit the tour was written against. Anchors are followed forward
  through renames and diffs, and each step says whether its code moved, changed or was removed, with the original
  beside the current and the commit that removed it.
- **Walks plans, too.** A tour can propose changes that haven't been made: each is a patch, the size of one pull
  request, and a step shows the code as its change would leave it, with what it adds and removes. Changes can be laid
  over one another and span repos.
- **Shows the system.** One Mermaid map per tour, with the current step highlighted; Mermaid diagrams in step
  bodies; four animated visuals (sequence, flow, state, timeline) declared as data.
- **Links out.** Typed link cards with variables, permalinks at the exact commit, and open-in-editor with per-file
  rules.
- **Says what a feature flag is doing now.** A `flag` card shows a LaunchDarkly flag's live status: on or off, each
  rule in the order it is evaluated, and what it serves. It needs a token you store yourself; see
  [Feature flags](#feature-flags).
- **Is safe to point at a stranger's tour.** Tours can't run code, reads are confined to each repo, and the only
  things Docent ever does to a repo are a `git fetch` or `git clone` you confirm.

| | |
| --- | --- |
| ![A step whose code was edited after the tour was written, with the original beside the current](docs/screenshots/drift.png) | ![A step of a plan, showing the lines its change adds and removes](docs/screenshots/plan.png) |
| **Drift.** The code a step was written against, beside the code now. | **A plan.** The code as a change would leave it. |
| ![A flag card listing a LaunchDarkly flag's rules in the order they are evaluated](docs/screenshots/flag.png) | ![A sequence diagram part way through its messages](docs/screenshots/visual.png) |
| **A feature flag.** What it serves, rule by rule. | **An animated visual.** A sequence, part way through. |

Docent follows the system's appearance. The same tour in dark mode, on a step whose code has moved:

![The tour in dark mode, on a step whose anchor moved two lines since the tour was written](docs/screenshots/tour-dark.png)

The screenshots are of the browser tests' fixture; `make screenshots` retakes them.

## Commands

With no arguments, or a folder, `docent` opens the app. A subcommand runs headless.

```sh
docent .                            # open a folder: a repo, its .tours, or any folder of tours
docent open <tour> --step <id>      # open one tour at a step
docent new cache-invalidation       # scaffold a tour, a map and a body folder
docent resolve <tour> --step <id>   # print the code a step's anchor lands on
docent context <tour>               # the whole tour as one document, to hand to an LLM
docent validate --strict --json     # check tours against the schema and the code
docent check                       # for CI: fail if a change leaves a tour behind
docent stamp --hashes <tour>        # record the commits a tour is correct against
docent stamp --working-tree <tour>  # update a tour in the same change as its code
docent review <tour> --name <you>   # vouch for a tour you have walked
docent stale --json                 # tours the code has moved away from, with diffs
docent fmt                          # canonical formatting
docent guide                        # the authoring guide, written for an agent to follow
docent integrations                 # LaunchDarkly: is it on, and store or remove its token
docent doctor                       # what Docent sees: config, repos, editors, agents, integrations, git
```

## Configuration

`docent.json` in the opened folder (or any ancestor), and `~/.config/docent/config.json`, both JSON with comments:

```jsonc
{
  "repoRoots": ["~/work"],                    // folders that hold checkouts side by side
  "repos": { "api": "~/work/api-service" },   // or say exactly where one is
  "tourPaths": ["~/work/team-tours"],         // extra places to look for tours
  "vars": { "grafana": "https://grafana.example.com" },
  "editors": {
    "default": "zed",                         // zed, cursor, code, idea, goland, subl, or a custom one
    "rules": [                                // first match wins; workspace rules before your own
      { "match": "**/*.{java,kt}", "use": "idea" },
      { "repo": "infra", "use": "zed" }
    ],
    "custom": { "helix": { "argv": ["ghostty", "-e", "hx", "{path}:{line}:{col}"] } }
  }
}
```

Custom editors are only read from the user config.

### Asking an agent about a tour

Press `a` in a tour (or **Ask**) for a terminal under it, and **Start** to run an agent there that already has the
tour: every step's narrative and the code it shows, as Docent reads it. Docent finds Claude Code (`claude`) and
OpenCode (`opencode`) on your `PATH` and starts either one read-only: it can read the code, and it can't edit a file,
run a command or fetch a page. Nothing runs until you press Start.

Any other agent goes in the user config, and only there, as a command and its arguments:

```jsonc
{
  "agents": {
    "default": "opencode",                    // the one the pane offers first
    "custom": {
      "codex": {
        "command": "codex",
        "args": ["--sandbox", "read-only", "Read {{context_file}} first: it is the tour I am walking."]
      }
    }
  }
}
```

`{{context_file}}` becomes the path of a temporary file holding the tour. The Codex line above is an example taken
from its documentation, not something Docent has checked: look up your agent's own flags. Docent runs a custom agent exactly as
written and can't restrict it, so whether it is read-only is up to the arguments you give it. The pane marks it
**Not restricted by Docent** and asks before its first start.

For an LLM that isn't a terminal agent, **Copy as context** in the pane, or `docent context <tour> | pbcopy`, gives
you the same document to paste.

### Feature flags

A tour can name a LaunchDarkly flag, and Docent shows what it is doing. Storing a token is what turns this on:

```sh
docent integrations set launchdarkly   # prompts for the token and keeps it in the Keychain
docent integrations                    # is it on, and where the token came from
docent integrations remove launchdarkly
```

Use an access token with the read-only Reader role. `DOCENT_LAUNCHDARKLY_TOKEN` in the environment is used ahead of
the stored one. Then say which project and environment to read, in either config file:

```jsonc
{
  "integrations": {
    "launchdarkly": {
      "project": "default",
      "environment": "{{env}}", // follows the tour's env variable
      "environments": { "prod": "production", "staging": "test" } // where the names differ
    }
  }
}
```

A tour only ever supplies a flag's key. Where the request goes and the token it carries come from you: `host` is
read only from your own config, never from a `docent.json` that arrived with a repo. With no token, nothing reaches
the network.

## Development

Needs Go, pnpm, golangci-lint and Docker (for shellcheck).

```sh
make setup    # dependencies, plus the WebKit build the browser tests use
make dev      # run the app with hot reload
make build    # build bin/docent
make format lint test
make skill    # regenerate skill/ after changing the guide
```

## Releasing

Releases are cut from a Mac, with one command:

```sh
make release VERSION=v0.1.0
```

It builds a universal `Docent.app`, signs it with the Developer ID Application certificate in your keychain,
notarizes it, asks once, then publishes the zip as a GitHub release and updates the cask in
[primandproper/homebrew-tap](https://github.com/primandproper/homebrew-tap). `DRY_RUN=1` stops after signing.

One-time setup, on the Mac that releases:

- A **Developer ID Application** certificate in the login keychain.
- Notarization credentials stored in the keychain:
  `xcrun notarytool store-credentials docent --apple-id <you> --team-id <TEAMID>`. It asks for an app-specific
  password, made at account.apple.com.
- `gh` logged in as someone who can push to this repo and the tap.

Nothing is kept in files or in GitHub secrets. The icon is rebuilt from `packaging/icon/` with `make icons`.
