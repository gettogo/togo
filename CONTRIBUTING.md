# Contributing to Togo

This guide covers setup, what you can work on without an Apple account, and how to submit a merge request on GitLab.

## Setup

Install Go at the version pinned in `helper/go.mod` and tmux 3.2 or later. The relay needs Node.js. The app needs a Mac with Xcode and XcodeGen. Clone the [GitLab repository](https://gitlab.com/gettogo/togo) before running these commands.

```sh
make build        # the togo helper, into helper/bin
make lint test    # gofmt, go vet and the helper tests
make relay-test   # the push relay
make togokit-test # the TogoKit Swift package, on a Mac
make repo-docs-check  # links and copy in these documents
```

For the app, on a Mac:

```sh
make ios-bootstrap   # simulators, signing team, Togo.xcodeproj
make ios-test
make ios-snapshots
```

The Xcode project is generated from `apps/ios/project.yml` and is not committed. Run `make ios-gen` after changing `project.yml` or adding files.

## Work that needs no Apple account

The helper, agent adapters, relay and protocol schema build and test on macOS or Linux with no Apple developer account. The Swift packages in `packages/` also test on a Mac without one. Only running the app on a device and the push path through Apple need a team.

## Good first issues

- **Agent adapters.** Each agent Togo supports has an adapter in `helper/internal/harness/adapters`: a YAML file naming the agent's structured sources (hooks, status line, transcripts, an app server) and actions, plus small Go mappers that turn them into chat items. The Claude Code and Codex ones show the full shape; `hookstyle` covers agents whose hooks follow Claude Code's. Fixes for an agent's newer version, and adapters for agents Togo does not know yet, are welcome. A new adapter, or a new capability in an existing one, must come with tests for its cells: `make coverage-matrix` lists them per agent, and the test `TestCoverageRatchet` fails until each cell has a test that names it with `coverage.Covers` or is listed in `helper/internal/harness/coverage/missing.txt`, a list that may only get shorter.
- **Themes.** Terminal color themes for the app.
- **Keyboard presets.** Key rows above the software keyboard for particular agents and tools.

Look for the `good first issue` label or open an [issue on GitLab](https://gitlab.com/gettogo/togo/-/issues) to agree on scope before starting a larger change.

## Code style

- Comments explain why: a constraint, an invariant or a choice that is not obvious. They do not narrate the next line. No commented-out code. A TODO names its owner and the reason it is waiting.
- Go: `gofmt` and `go vet` clean. Every package has a package doc comment, and doc comments on exported names start with the name. Wrap errors with context, as in `fmt.Errorf("tmux new-session: %w", err)`.
- Swift: Swift 6 with strict concurrency and no warnings. `///` docs on public API where the name does not say it all.
- Processes run from argv arrays. Nothing the user or a repository controls (session names, paths, agent names) reaches a shell.
- The helper never opens a listening network port.
- Never log secrets, and never read an agent's credential files.
- Keep files under 500 lines. Prefer names to comments and small functions to clever ones. No speculative abstractions.
- Tests assert behaviour, and their names say what the behaviour is.
- App copy: no emoji, no em dashes, no uppercase section labels. The accent color is reserved for things that need the user.

## Commits and sign-off

Sign off every commit with `git commit -s`. The `Signed-off-by` line certifies under the [Developer Certificate of Origin](https://developercertificate.org/) that you wrote the change or have the right to submit it under the project's licenses. CircleCI checks the sign-off.

Contributions to the app (`apps/` and `packages/`) are licensed under the GNU General Public License v3 with the additional permission for app store distribution, both stated in [LICENSE](LICENSE). By adding the `Signed-off-by:` line you confirm the [Developer Certificate of Origin](https://developercertificate.org) and that you submit your change under those terms. Contributions to `helper/`, `relay/` and `protocol/` are licensed under MIT.

Write commit subjects in the imperative mood and under 72 characters. Add a body when the reason for the change is not obvious from the diff.

## Merge requests

- Open a [merge request on GitLab](https://gitlab.com/gettogo/togo/-/merge_requests). Keep it to one change and use the template to describe what you changed and how you tested it.
- CircleCI runs Linux checks for every branch. macOS jobs run automatically on `main`, `release-*` branches and `v*` tags. On other branches a maintainer can approve the macOS jobs. For an app change, run `make togokit-test` and `make ios-test` locally and record the results in the merge request.
- UI changes include screenshots in light and dark mode, and updated snapshot references when the change is intended.
- The project owner reviews changes before merge. Expect questions about behaviour, tests and naming. Review is about the code, never the person.

## Security issues

Do not open a public issue for a vulnerability. Follow [SECURITY.md](SECURITY.md).

## Conduct

Everyone taking part follows the [Code of Conduct](CODE_OF_CONDUCT.md).
