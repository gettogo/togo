#!/usr/bin/env bash
# Runs the app-driven end-to-end tests: the app on a simulator, connected over SSH to a
# helper this script stages with stand-in agents. Nothing here touches an installed
# helper: the staged one has its own home, its own tmux server and its own SSH server
# on 127.0.0.1.
#
# Usage: scripts/e2e-app.sh [-only-testing:TogoUITests/AppE2ETests/<test> ...]
# The default suite uses the helper's normal request lifetime. Run the expiry case separately:
#   IOS_E2E_APPROVAL_TTL=10s scripts/e2e-app.sh \
#     -only-testing:TogoUITests/AppE2ETests/testAnswersQuestionAndApprovalAfterTheirOriginalLifetime
# Environment:
#   IOS_E2E_DEST     xcodebuild destination (default: the iPhone test simulator)
#   IOS_E2E_RESULTS  folder for the result bundle, screenshots and video
#                    (default: apps/ios/DerivedData-AppE2E/results)
#   IOS_E2E_RECORD   set to 1 to record the simulator's screen for the whole
#                    test run into <results>/recording.mp4, passing or not
#                    For a viewing copy, run scripts/e2e-app-viewing-clip.py
#                    <results> 'AppE2ETests/testName()'.
#   IOS_E2E_RECORD_IDLE  set to 1 to wait for the one-minute load to fall below 4
#                        before starting the recorder with its native HEVC codec
#   IOS_E2E_REAL_AGENT  set to opencode to run the real OpenCode (2.x, found on PATH)
#                    instead of its stand-in, with a cheap OpenRouter model, for
#                    recorded demonstration runs. OPENROUTER_API_KEY must be in the
#                    environment of this script (load it in your shell first; the
#                    script never prints it). The agent's config and data live in
#                    the staged sandbox, never in your own OpenCode folders.
#                    A real-agent run costs money and is not repeatable: replies
#                    differ every time, so the scripted flows that expect fixed
#                    text do not apply.
#   IOS_E2E_REAL_MODEL  model for it (default openrouter/anthropic/claude-haiku-4.5)
#   IOS_E2E_APPROVAL_TTL  how long the staged helper keeps a request before it
#                    renews or drops it, as a duration (default: the helper's normal 600s)
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
derived="$root/apps/ios/DerivedData-AppE2E"
results="${IOS_E2E_RESULTS:-$derived/results}"
dest="${IOS_E2E_DEST:-platform=iOS Simulator,name=iPhone 17}"
work=$(mktemp -d "${TMPDIR:-/tmp}/togo-e2e-app.XXXXXX")
host_pid=""
sim_udid=""
rec_pid=""

stop_recording() {
  if [ -n "$rec_pid" ] && kill -0 "$rec_pid" 2>/dev/null; then
    # simctl finishes the file when it is interrupted.
    kill -INT "$rec_pid" 2>/dev/null || true
    wait "$rec_pid" 2>/dev/null || true
  fi
  rec_pid=""
}

# The Reduce Motion flow turns the simulator's own setting on and puts it back when it
# ends. A test that is cut off cannot put it back, and the next run would then start
# with motion reduced, so the setting is switched off here whenever it is found on.
restore_motion() {
  [ -n "$sim_udid" ] || return 0
  if [ "$(xcrun simctl spawn "$sim_udid" defaults read com.apple.Accessibility ReduceMotionEnabled 2>/dev/null)" = "1" ]; then
    xcrun simctl spawn "$sim_udid" defaults write com.apple.Accessibility ReduceMotionEnabled -bool NO 2>/dev/null \
      && echo "e2e-app: Reduce Motion was left on in the simulator; switched it off" >&2
  fi
}

cleanup() {
  status=$?
  stop_recording
  restore_motion
  if [ -n "$host_pid" ] && kill -0 "$host_pid" 2>/dev/null; then
    kill -TERM "$host_pid" 2>/dev/null || true
    wait "$host_pid" 2>/dev/null || true
  fi
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT INT TERM

command -v tmux >/dev/null || { echo "e2e-app: tmux is needed for the staged helper" >&2; exit 1; }

sim_name=$(printf '%s' "$dest" | sed -n 's/.*name=\([^,]*\).*/\1/p')
sim_udid=$(xcrun simctl list devices available -j 2>/dev/null | /usr/bin/python3 -I -c '
import json, sys
for devices in json.load(sys.stdin)["devices"].values():
    for device in devices:
        if device["name"] == sys.argv[1]:
            print(device["udid"]); sys.exit(0)' "$sim_name" 2>/dev/null || true)

# A real-agent run spends money on every prompt. The scripted flows send prompts written
# for the stand-in agents, so with a real agent only the tests made for it may run.
if [ -n "${IOS_E2E_REAL_AGENT:-}" ]; then
  [ $# -gt 0 ] || { echo "e2e-app: with IOS_E2E_REAL_AGENT, name the tests to run with -only-testing:...WithRealOpenCode" >&2; exit 2; }
  for arg in "$@"; do
    case "$arg" in
      -only-testing:*WithRealOpenCode) ;;
      *) echo "e2e-app: with IOS_E2E_REAL_AGENT only -only-testing:...WithRealOpenCode tests may run, not: $arg" >&2; exit 2 ;;
    esac
  done
fi
tmux_version=$(tmux -V)
export TEST_RUNNER_TOGO_E2E_TMUX_VERSION="$tmux_version"
export TEST_RUNNER_TOGO_E2E_RECORD="${IOS_E2E_RECORD:-0}"
export TEST_RUNNER_TOGO_E2E_REAL_AGENT="${IOS_E2E_REAL_AGENT:-}"

echo "e2e-app: building the helper, the test host and the stand-in agent"
(cd "$root/helper" && go build -o "$work/togo" ./cmd/togo \
  && go build -o "$work/togo-e2e-host" ./cmd/togo-e2e-host \
  && go build -o "$work/togo-standin" ./cmd/togo-standin)

echo "e2e-app: starting the staged helper"
host_args=(start --togo "$work/togo" --standin "$work/togo-standin" --ready-file "$work/ready.json")
export TEST_RUNNER_TOGO_E2E_APPROVAL_TTL="${IOS_E2E_APPROVAL_TTL:-}"
if [ -n "$TEST_RUNNER_TOGO_E2E_APPROVAL_TTL" ]; then
  host_args+=(--approval-ttl "$TEST_RUNNER_TOGO_E2E_APPROVAL_TTL")
fi
if [ -n "${IOS_E2E_REAL_AGENT:-}" ]; then
  host_args+=(--real-agent "$IOS_E2E_REAL_AGENT")
  if [ -n "${IOS_E2E_REAL_MODEL:-}" ]; then
    host_args+=(--real-model "$IOS_E2E_REAL_MODEL")
  fi
fi
"$work/togo-e2e-host" "${host_args[@]}" >"$work/host.out" 2>"$work/host.log" &
host_pid=$!
unset OPENROUTER_API_KEY
for _ in $(seq 1 300); do
  [ -s "$work/ready.json" ] && break
  kill -0 "$host_pid" 2>/dev/null || { echo "e2e-app: the test host exited:" >&2; cat "$work/host.log" >&2; exit 1; }
  sleep 0.1
done
[ -s "$work/ready.json" ] || { echo "e2e-app: the test host was not ready in 30 s" >&2; cat "$work/host.log" >&2; exit 1; }

# The host's "env" object holds the values in the encodings the app reads. xcodebuild
# hands variables named TEST_RUNNER_<NAME> to the test runner as <NAME>.
# Split at the first "=" only: a Base64 value may end in "=".
while IFS= read -r entry; do
  export "TEST_RUNNER_${entry%%=*}=${entry#*=}"
done < <(/usr/bin/python3 -I -c '
import json, sys
for name, value in json.load(open(sys.argv[1]))["env"].items():
    print(name + "=" + str(value))
' "$work/ready.json")

mkdir -p "$results"
bundle="$results/AppE2E.xcresult"
rm -rf "$bundle" "$results/attachments"

xcode() {
  xcodebuild -project "$root/apps/ios/Togo.xcodeproj" -scheme TogoUITests \
    -derivedDataPath "$derived" -skipPackagePluginValidation -skipMacroValidation -quiet \
    -configuration Debug -destination "$dest" "$@"
}
run_tests() {
  xcode -parallel-testing-enabled NO \
    -test-timeouts-enabled YES -default-test-execution-time-allowance 180 \
    -maximum-test-execution-time-allowance 300 \
    -resultBundlePath "$bundle" "$@"
}
if [ $# -eq 0 ]; then
  set -- -only-testing:TogoUITests/AppE2ETests
fi

echo "e2e-app: running the tests on $dest"
set +e
if [ "${IOS_E2E_RECORD:-}" = "1" ]; then
  # Build first, so the recording holds the tests and not the compiler.
  xcode build-for-testing
  status=$?
  if [ "$status" -eq 0 ]; then
    name=$(printf '%s' "$dest" | sed -n 's/.*name=\([^,]*\).*/\1/p')
    udid=$(xcrun simctl list devices available -j | /usr/bin/python3 -I -c '
import json, sys
for devices in json.load(sys.stdin)["devices"].values():
    for device in devices:
        if device["name"] == sys.argv[1]:
            print(device["udid"]); sys.exit(0)
sys.exit(1)' "$name")
    if [ -n "$udid" ]; then
      xcrun simctl bootstatus "$udid" -b >/dev/null
      codec=h264
      if [ "${IOS_E2E_RECORD_IDLE:-}" = "1" ]; then
        codec=hevc
        quiet=0
        for _ in $(seq 1 120); do
          load=$(LC_ALL=C uptime)
          echo "e2e-app: $load"
          if echo "$load" | awk -F 'load averages?: ' '{exit !($2 != "" && $2+0 < 4)}'; then
            quiet=1
            break
          fi
          sleep 5
        done
        [ "$quiet" = 1 ] || echo "e2e-app: the machine did not go quiet in 10 minutes; recording anyway" >&2
      fi
      xcrun simctl io "$udid" recordVideo --codec "$codec" --force "$results/recording.mp4" >/dev/null 2>&1 &
      rec_pid=$!
    else
      echo "e2e-app: no simulator named \"$name\" to record" >&2
    fi
    run_tests "$@" test-without-building
    status=$?
    stop_recording
  fi
else
  run_tests "$@" test
  status=$?
fi
set -e

# Screenshots of every step, and the screen recording of a failed test, come out of the
# result bundle for the report.
if [ -d "$bundle" ]; then
  xcrun xcresulttool export attachments --path "$bundle" --output-path "$results/attachments" >/dev/null 2>&1 \
    || echo "e2e-app: could not export attachments from $bundle" >&2
  echo "e2e-app: results in $results"
fi
if [ "$status" -ne 0 ]; then
  echo "e2e-app: tests failed; the staged helper log follows" >&2
  tail -n 40 "$work/host.log" >&2 || true
fi
exit "$status"
