.PHONY: lint test build check-trailers relay-test downloads-test lint-motion \
	togokit-test ios-sims ios-bootstrap ios-gen ios-build ios-test ios-ui-test ios-launch-perf ios-scroll-perf ios-snapshots ios-snapshots-record \
	ios-release-check release-build release-test install-test repo-docs-check tokens tokens-check togopush-test watch-test \
	replay-check conformance ci-scripts-test ci-rpc-386-test ci-replay-test coverage-matrix e2e-test ios-e2e

IOS_DIR := apps/ios
IOS_PROJECT := $(IOS_DIR)/Togo.xcodeproj
IOS_DERIVED := $(IOS_DIR)/DerivedData
IOS_TEST_DEST := platform=iOS Simulator,name=iPhone 17
WATCH_TEST_DEST := platform=watchOS Simulator,name=Apple Watch Series 11 (46mm)
# SwiftTerm (via TogoTerminal) ships a build plugin; unattended builds cannot
# click through the trust prompt, so validation is skipped for packages and macros.
XCODEBUILD := xcodebuild -project $(IOS_PROJECT) -scheme Togo -derivedDataPath $(IOS_DERIVED) \
	-skipPackagePluginValidation -skipMacroValidation -quiet

lint:
	@files="$$(gofmt -l helper)"; \
	if [ -n "$$files" ]; then echo "gofmt -l reports:"; echo "$$files"; exit 1; fi
	cd helper && go vet ./...
	cd helper && go run ./cmd/filecheck

# The end-to-end suite (the engine driven through recorded and generated
# agent sessions, and the preview launcher over real tmux) runs in
# e2e-test, its own CI job.
E2E_PKGS := ./internal/harness/e2e/... ./internal/harness/enginetest/... ./cmd/togo-tape/... ./internal/preview/...

# Twenty minutes per package: with the race detector the engine's tests pass
# Go's limit of ten on a busy hosted Mac.
test:
	cd helper && go test -race -timeout 20m $$(go list ./... | grep -v -e /internal/harness/e2e/ -e /internal/harness/enginetest -e /cmd/togo-tape -e /internal/preview)

# The suite's packages, two at a time. The race detector runs on the rig
# (enginetest) alone: across the scenarios it multiplies their time
# several fold.
e2e-test:
	cd helper && go test -p 2 $(E2E_PKGS)
	cd helper && go test -race ./internal/harness/enginetest

build:
	cd helper && go build -o bin/togo -ldflags "-X github.com/gettogo/togo/helper/internal/version.Version=$$(git describe --always --dirty)" ./cmd/togo

# CI's targeted checks also run without the iOS app or a simulator.
ci-rpc-386-test:
	cd helper && GOARCH=386 go test ./internal/rpc/...

ci-replay-test:
	swift test --package-path packages/TogoKit --filter 'ReplayTests|ReplayScenarioTests|ReplayEdgeTests|Workspace[A-Za-z]*Tests'

# TogoKit's integration test runs the real helper, so the binary must exist.
togokit-test: build
	swift test --package-path packages/TogoKit

# Recorded agent sessions replayed through the helper's push rules and the app's state.
replay-check:
	scripts/check-replay.sh

# The standard scenarios on every coding agent installed on this machine. Real sessions, real
# model calls: make conformance ARGS="--only opencode,pi --openrouter"
conformance:
	scripts/check-conformance.sh $(ARGS)

# Which agent, capability and lifecycle cells have tests, and which are still on the list in
# helper/internal/harness/coverage/missing.txt.
coverage-matrix:
	cd helper && go run ./internal/harness/coverage/cmd/coverage-report

ci-scripts-test:
	scripts/ci/install-agents-test.sh
	python3 -B scripts/test_prepare_protobuf.py

# Reproducible helper release assets in dist/. VERSION is required, e.g.
# VERSION=v1.0.0. ALLOW_DIRTY=1 makes a development build: it is marked dirty
# and written to dist/dev/, never next to release assets.
RELEASE_DIR := $(if $(ALLOW_DIRTY),../dist/dev,../dist)
release-build:
	@test -n "$(VERSION)" || { echo "release-build: VERSION is required, e.g. VERSION=v1.0.0" >&2; exit 1; }
	@test -z "$(ALLOW_DIRTY)" || echo "release-build: development build, output goes to dist/dev and is not releasable" >&2
	cd helper && go run ./cmd/togo-release build --version "$(VERSION)" --out ../dist --module-dir . $(if $(ALLOW_DIRTY),--allow-dirty)
	cd helper && go run ./cmd/togo-release sums $(RELEASE_DIR)

release-test:
	cd helper && go test ./internal/release/... ./cmd/togo-release/... ./internal/version/...

# Runs scripts/install.sh against signed test releases on 127.0.0.1.
install-test:
	./scripts/install-test.sh

check-trailers:
	@test -n "$(RANGE)" || { echo "check-trailers: RANGE is required, e.g. RANGE=HEAD~1..HEAD" >&2; exit 1; }
	./scripts/check-trailers.sh "$(RANGE)"

ios-sims:
	./scripts/ios-sims.sh

ios-bootstrap:
	./scripts/bootstrap-ios.sh

ios-gen:
	cd $(IOS_DIR) && xcodegen generate --quiet

ios-build: ios-gen
	$(XCODEBUILD) -configuration Debug -destination 'generic/platform=iOS Simulator' build

# Every animation in the app goes through a motion role; the script checks its own rules first.
lint-motion:
	./scripts/check-motion.sh

ios-test: ios-gen lint-motion
	$(XCODEBUILD) -configuration Debug -destination '$(IOS_TEST_DEST)' -skip-testing:TogoSnapshotTests test

# End-to-end tests driven through the app: the app on a simulator, connected over SSH
# to a helper staged for the run with stand-in agents. IOS_E2E_DEST picks the simulator.
ios-e2e: ios-gen
	./scripts/e2e-app.sh

# UI tests launch the app on fake services, on any iPhone or iPad simulator.
ios-ui-test: ios-gen
	xcodebuild -project $(IOS_PROJECT) -scheme TogoUITests -derivedDataPath $(IOS_DERIVED) \
		-skipPackagePluginValidation -skipMacroValidation -quiet \
		-configuration Debug -destination '$(IOS_TEST_DEST)' test

# Budgets the system measures: cold launch to responsive (Release, median of five under 1 s)
# and a wide-diff fling (hitch ratio under 5 ms/s). On an overloaded Mac the tests skip and
# say the budget is unverified; ENFORCE=1 makes a skip fail instead.
PERF_RESULTS := $(IOS_DERIVED)/perf
ios-launch-perf: ios-gen
	rm -rf $(PERF_RESULTS)/launch.xcresult
	TEST_RUNNER_TOGO_ENFORCE_FRAME_BUDGET=$(ENFORCE) \
	xcodebuild -project $(IOS_PROJECT) -scheme TogoUITests -derivedDataPath $(IOS_DERIVED) \
		-skipPackagePluginValidation -skipMacroValidation -quiet \
		-configuration Release -destination '$(IOS_TEST_DEST)' -resultBundlePath $(PERF_RESULTS)/launch.xcresult \
		-only-testing:TogoUITests/LaunchPerformanceUITests test
	ENFORCE=$(ENFORCE) ./scripts/ios-perf-check.sh $(PERF_RESULTS)/launch.xcresult ApplicationFirstFramePresentationResponsive 1.0

# The scripted machines only exist in Debug builds, so the fling is measured in Debug. The
# simulator reports a scroll's duration but not its hitches, so the hitch budget is checked
# on a device: IOS_TEST_DEST='platform=iOS,name=<device>'.
ios-scroll-perf: ios-gen
	rm -rf $(PERF_RESULTS)/scroll.xcresult
	TEST_RUNNER_TOGO_ENFORCE_FRAME_BUDGET=$(ENFORCE) \
	xcodebuild -project $(IOS_PROJECT) -scheme TogoUITests -derivedDataPath $(IOS_DERIVED) \
		-skipPackagePluginValidation -skipMacroValidation -quiet \
		-configuration Debug -destination '$(IOS_TEST_DEST)' -resultBundlePath $(PERF_RESULTS)/scroll.xcresult \
		-only-testing:TogoUITests/ReviewUITests/testWideDiffFlingUnderHitchBudget test
	ENFORCE=$(ENFORCE) ./scripts/ios-perf-check.sh $(PERF_RESULTS)/scroll.xcresult hitchTimeRatio 5

# References only match renders from the iPhone 17 simulator at its default settings.
ios-snapshots: ios-gen
	$(XCODEBUILD) -configuration Debug -destination '$(IOS_TEST_DEST)' -only-testing:TogoSnapshotTests test

# TEST_RUNNER_ variables reach the test process with the prefix removed.
ios-snapshots-record: ios-gen
	TEST_RUNNER_SNAPSHOT_TESTING_RECORD=all \
	$(XCODEBUILD) -configuration Debug -destination '$(IOS_TEST_DEST)' -only-testing:TogoSnapshotTests test || true
	$(MAKE) ios-snapshots

togopush-test:
	swift test --package-path packages/TogoPush

watch-test: ios-gen
	xcodebuild -project $(IOS_PROJECT) -scheme TogoWatch -derivedDataPath $(IOS_DERIVED) \
		-skipPackagePluginValidation -skipMacroValidation -quiet \
		-configuration Debug -destination '$(WATCH_TEST_DEST)' test

# Signing is off because this checks what the Release binary contains, not
# whether it can be provisioned; that happens in Xcode against the team. The
# release-key guard is skipped here; scripts/check-release-key.sh runs it alone.
ios-release-check: ios-gen
	$(XCODEBUILD) -configuration Release -destination 'generic/platform=iOS' CODE_SIGNING_ALLOWED=NO \
		TOGO_ALLOW_TEST_RELEASE_KEY=YES build
	./scripts/ios-release-check.sh $(IOS_DERIVED)/Build/Products/Release-iphoneos/Togo.app

tokens:
	swift scripts/gen-tokens.swift

tokens-check:
	swift scripts/gen-tokens.swift --check

relay-test:
	scripts/relay-deploy-test.sh
	cd relay && npm ci && npm test && npx tsc --noEmit

downloads-test:
	cd downloads && npm ci && npm test && npx tsc --noEmit

# The fixture holds a dead link and an em dash, so the checker must reject it.
repo-docs-check:
	@out=$$(./scripts/check-repo-docs.sh scripts/testdata/repo-docs-bad 2>&1); \
	if [ $$? -eq 0 ] || ! echo "$$out" | grep -q 'dead link' || ! echo "$$out" | grep -q 'em dash'; then \
		echo "repo-docs-check: the checker accepted the bad fixture" >&2; exit 1; fi
	./scripts/check-repo-docs.sh
