# Recipes source scripts/libghostty_env.sh, which uses BASH_SOURCE; make's
# default /bin/sh (dash) rejects it with "Bad substitution".
SHELL := /bin/bash
.DEFAULT_GOAL := libghostty

.PHONY: web-client libghostty ensure-libghostty protocol-generate protocol-check build test test-tui test-ui-state test-core-startup test-runtime-owners test-request-prefix test-race-tui test-syntax test-acp test-clean-room-vm test-lsp test-browser design-audit layout-check workflow-check editor-assets-check lint lint-new conventions hooks bench-gate docs-check site-serve

# Regenerate explicitly after production-source edits. Checks never mutate files.
protocol-generate: ensure-libghostty
	. scripts/libghostty_env.sh && go run ./tools/wiregen

protocol-check:
	go run ./tools/wiregen -check

libghostty:
	./scripts/bootstrap_libghostty.sh

# Windows builds a .lib with the PowerShell bootstrap; other systems a .a.
ifeq ($(OS),Windows_NT)
ensure-libghostty:
	@powershell -NoProfile -ExecutionPolicy Bypass -File scripts/bootstrap_libghostty.ps1
else
ensure-libghostty:
	@./scripts/bootstrap_libghostty.sh
endif

editor-assets-check:
	go test ./text/emmet ./text/snippet

# The browser client bundle is generated into app/internal/webpage/dist and
# embedded in the binary; a build without it serves a page that says so.
web-client:
	go run ./tools/webbuild

build: ensure-libghostty protocol-check editor-assets-check web-client
	. scripts/libghostty_env.sh && go build ./... && go build -o crude .

# Full repository coverage, with exhaustive groups for the largest packages.
test: ensure-libghostty protocol-check
	. scripts/libghostty_env.sh && python3 scripts/test_go.py

# Full TUI test suite (all tui packages).
test-tui: ensure-libghostty protocol-check
	. scripts/libghostty_env.sh && go test ./tui/...

# Fast pre-merge coverage: components, frame-state seeds and reviewed actions.
test-ui-state: ensure-libghostty
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(Voice|Dictation|RelayConversation|RealtimeAnswersTheCall)' ./agent/voice ./core ./workspace/fileio ./tui/screens/settingspages ./tui/viewmodel ./tui/voicecall
	go test -count=1 -timeout=90s ./internal/filelink
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(MarkdownFileLinksLeaveMountsAsText|WorkspaceTrustSaveBusyAndFailure|AnalysisTrustFailureKeepsRestrictedModeAvailable)' ./tui/rendering ./tui/viewmodel ./core
	cd third_party/glamour && go test -mod=readonly -count=1 -timeout=90s ./...
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(FileIconWrapsWithPath|ProjectDiffHeadings|WorkspaceMarkdownLinkLabels|WorkspaceLinkOpensFromShortenedText|WorkspaceImageCaption|TableFileLinks|ProjectPath|ChatFileLinksOpenFromPaintedText|FileTabTooltip|ExternalFileTabTooltip|DocumentLinksResolveFromTheFile)' ./tui/viewmodel ./tui/tools ./tui/screens/markdownview ./tui/chatprojection
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(SettingsAgent(Removal|Discard)Prompt|LargeFileOffersRevealWithoutLaunchingFile|FailedRemoteFileOffersPathNotDesktopLaunch|DocumentCapacityReportsCountNotFileSize|BackgroundJobMouseTerminationKeepsOtherJobsAndSessionAlive|BackgroundCommandChangesReachChatWithoutAnotherTurn|AgentCommandNoticeLifetimeOutlivesAgentTurn|UsageRingTicksReuseSettings|UsageRingOffStopsEveryHeaderUsageRead)$$' ./tui/viewmodel ./workspace/livedoc ./core ./workspace
	go test -count=1 -timeout=90s -run '^Test(UIStall|UIStack|FirstLoopBinds|StalledUpdate|StallStack|ArchivedStallReport)' ./internal/metrics ./internal/perfdata ./tui/perf
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(ResponsesVideo|MediaPreview|MediaSignatures|MediaByteAdmission|ProtocolMediaSupport|E2EProtocolMediaEncoding|ReadFile.*Multimodal)' ./agent/tools ./agent/provider ./agent/session ./agent/turnloop
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(ImageOutputDrawsOnAWorker|NotebookKernelPickerPreserves|NotebookKernelRefreshAttaches|NotebookToolbar|NotebookSyntax|NotebookControl|NotebookAskCrude|NotebookGraphics|NotebookPlotly|NotebookPopup|NativePictureKeeps|PlotlyPartial|StdinAfterTall|StdinLateAnswer|SixelMotion|TallInlineImage)' ./core ./tui/viewmodel ./tui/screens/notebookview ./tui/screens/sceneview ./tui/screens/shellchat
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s ./tui/imagepreview ./tui/screens/panelchrome
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(SVGFileOpensWithItsDrawing|SVGPreviewCache|ImageReopen|ExternalFileShortcut|ExternalMixedSelection|ProtectedSave|PermissionBoundToOneSave|AutomaticRegex|GitChanges|GitPreparation|InspectStrictSelectorsAndContinuationBinding)' ./tui/viewmodel ./internal/metrics ./workspace/docsave ./text/textsearch ./core
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s ./tui/agentnav ./tui/filetree ./tui/ui ./tui/compositor ./tui/screens/backgroundjobs ./tui/screens/memorybrowser
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s ./tui/screens/activitybar ./tui/screens/activitylist ./tui/screens/capabilitypicker ./tui/screens/diffview ./tui/screens/filepicker ./tui/screens/gitdiff ./tui/screens/gitpanel ./tui/screens/launcher ./tui/screens/perfdash ./tui/screens/problems ./tui/screens/sessionsettings ./tui/screens/shellchat ./tui/screens/shellfooter ./tui/screens/shellheader ./tui/screens/shelltabs ./tui/screens/shelltree ./tui/screens/statusoverview
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s ./tui/screens/findinfiles ./tui/screens/gitmerge ./tui/screens/gitreview ./tui/screens/localhistory ./tui/screens/markdownview ./tui/screens/question ./tui/screens/settingspages
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(AgentHeaderKeepsPricedSubtotalAfterModelSwitch|OverviewDistinguishesUnpricedAndFreeSessions)$$' ./tui/viewmodel ./tui/screens/workspacehub
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(PreviousAgentsUseRecencyAfterCoreRestart|WorkspaceSessionsOrderByUse|CLISessionsResumeMostRecentlyUsed)$$' ./tui/viewmodel ./workspace ./app
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^TestTranscript(History|ReadsExactEarlierWork)' ./core ./agent/sessiondb
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(ComposerMention|ConnectedCapabilityMentions|ComposerDraftRoundTripWithDB|MentionRechecks|SteeringContextIsPrivate|RetiredCapabilityViews|CapabilityAttention|Palette(ListsGlobalCommandsOnly|IconsUseOneCompleteSetPerFontMode|HidesCommandsThatCannotAct))' ./tui/viewmodel ./tui/input ./tui/viewstate ./agent/capability ./agent/collaboration ./workspace
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(ActivityRailBorderStaysFixedBesideFiles|PaneDividerJourneys|MainPaneJourneyNestedDividersAndCompactKeyboard|SidebarSplitDividerDrag.*|ComparisonTabPlusHoverUsesTheSharedHitTarget|ApplyThemePreset_PreservesExplicitNerdFontPreference|SettingsScopeRetainsTheOtherDraft|SettingsPlacementKeepsTheSavingOwner|SettingsDeckCloseAndPlacementRestore|SettingsShortcutAndSidebarDoNotLeaveModal|SettingsSearchActivatesOneWorkingTab|RemoteShellShowsWarningsAndHintsForAnUnopenedFile)$$' ./tui/viewmodel
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(CodeToolsMountedSettingsJourneyAndSafeConfirmation|LanguageToolRowsSelectContextAndOpen|ConnectedCommandOutputAndChatReveal|ConnectedCommandViewFollowsDeclaredFileWhileRunning|ErrandHeaderChangesMenuWithVisibleSource|ErrandUsageMenuAlignsPinAndAccountColumns|ErrandOAuthUsageMenuAndPin|ConnectedSuggestionCaretMoveCancelsTheRunningRequest)$$' ./tui/viewmodel
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(EditorAbbreviation|EditorLocal|EditorWrapAbbreviation|ConnectedMountedTerminalHandoff)' ./tui/viewmodel
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(SessionMemorySwitchKeepsPrefixAndStopsReadsAndWrites|SessionMemoryOffSurvivesResume|SessionMemoryNoticesFollowAcceptedContext|ResponsesDeltaSessionToolsTurnsAndPassiveResume|PrepareReferencesFailsClosed|ControlSessionMemoryFieldSetAndReset|ConnectedSessionMemorySettingsJourney|HistoricalJobAlertsStayInEvidenceNotNotices|DenseNoticeFooterReads|ThinkingStripClickOpensAndClosesHiddenLiveTrace)$$' ./agent/session ./core ./workspace ./core/shellport/remote ./tui/viewmodel
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^FuzzAppFrameState$$' ./tui/viewmodel
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^(TestProgressReply|TestConnectedReplyIsVisibleBeforeWaitFinishes|TestConnectedPromptAppearsWhenContinuingParkedRun|TestConnectedTranscriptKeepsLiveOrderAfterColdReopen|TestRestoredTranscriptKeepsAddressedDeliveryOrder|TestRestoredLegacyReplyUsesExactAcceptanceEvidence|TestDisplayEvidenceSurvivesOlderBuildUpgrades|TestDisplayTimingRetainsFirstAppearanceAcrossRecovery|TestRemoteAppJourneyCompactDuringActiveTurnIsAccepted|TestRemoteAppJourneyStaleIdleShellSteersPeerRun|TestQueuedCompactionFollowsLiveOutputAndBecomesOneBoundary|TestWaitingPromptWraps|TestRenderPendingSteeringUsesCanonicalActivityDot)' ./agent/turnloop ./agent/session ./agent/sessiondb ./workspace ./workspace/transcript ./tui/chatprojection ./tui/viewmodel
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(StoppedSteering|WaitSkipsOtherRunsSteering|PassiveSteering|RemoteAppJourneyStopWithPendingSteering)' ./agent/collaboration ./agent/session ./workspace ./tui/viewmodel
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(ConnectedGitChangesCheckboxJourney|ConnectedGitHistory(Amend|SearchAndFilters)|GitHistoryMenuTargetsPaintedRowAcrossPlacements|GitLogPagesRejectOldResults|GitUndoFromHistoryKeepsOriginalCommit|GitWorktreeApplyRejectsADocumentOpenedAfterReview|GitNativePatchPreservesAcceptedUnsavedText|GitShelfLeavesDiskAloneWhenDocumentCheckFails|AgentViewIndependentShellNavigationPreservesSharedLifecycle)$$' ./tui/viewmodel ./workspace
	. scripts/libghostty_env.sh && go test -count=1 -timeout=120s -run '^Test(ApplicationPromptHistoryWithoutWorkspace|SessionClearCommitsExactReviewedCleanup|AnalysisStartupFolderCheckRetry|PredictionStartupReopensSavedConsent|TransientFolderCheckDoesNotAskForTrustAgain|AnalysisCore(ReopensTrustedFolder|ReplacedFolderAsksAgainWithoutNotice)|SessionClearChoicesUseOnlyApplicationSettings|AgentCommandNoticeLeavesProcessExitInJobs|SessionClearConnectedComposerJourney|PromptHistoryMenuTargetsClickedRowNotSelection|NoticeMenuInspectsExactAgent|HistoryMenuTargetsExactSnapshot|SearchMenuOpensClickedFile|CapabilityStoreInstallsExactlyTheReviewedCard|CatalogCheckedCardsCopyTheExactGroup|CatalogRichOverviewAndInstallAtBothSizes)$$' ./core ./workspace ./tui/viewmodel ./tui/screens/settingspages
	go test -count=1 -timeout=90s -run '^Test(AutomaticCasePreference|DirectoryIdentity|GoToFileRanksNearby|ProjectSearchShallowFirst|ProjectSearchRequiresEvidence|FileNameSearchFiltersAndLateExactMatch|FuzzyRequiresCompleteQuery)' ./workspace/fileio ./text/textsearch
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(SearchResultsKeyboardRoundTrip|SearchClearCancelsRunningCatalog|SearchClearRefreshesBoundOverlays|ContextMenuClickClear|CommandPalettePrefersTypedCase|OpenFileSearchNavigatesMatches|TreeSearchShallowFirstFromFilterToEditor|TreeSearchKeyboardRoundTrip|TreeFilterTypingContractViewmodel|TreeContextActionsFollowTheClickedFile|WorkspaceSidebarHasNamePath|WorkspaceNavigationConsentAndLauncherJourney|AgentsViewShowsCurrentAndPreviousAgents|NewAgentRowActivatesOnSingleClick|ConnectionsSidebarContextMenuTargetsClickedConnection|PreviousAgentsShowSavedTree)' ./tui/startup ./tui/viewmodel
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(AgentCommandsRunInTheConfiguredShellEndToEnd|AgentCommandsFollowShellChangesOnUnix|AsyncCommandToolCaptureOnUnix|AgentShellAutoPrefersGitBashOnWindows|AgentAutoDoesNotChangeNewTerminalShell|WindowsCommandExamplesFollowTheUserNotTheToolShell|WindowsLaunchEvidenceDoesNotGuessFromInstalledShells|InvokingWindowsShellProcess|InvokingUnixShellProcess|LinuxPlatformDistinguishesTermuxAndGuests|WSLCustomKernelUsesInteropEvidence|UserCommandShellEvidenceAppendsWithoutRebasing|InstallerGitBashIsDetected|MainAgentChoosesTheAgentCommandShell)$$' ./agent/session ./agent/prompt ./agent/hostshell ./types/setting ./tui/screens/settingspages

test-core-startup: ensure-libghostty
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(ConnectCore|CoreLifetimeLock|DataUpdate|DetachedCoreUpdates|DirectFileProcess|DesktopProfiles|ShellSVGCompiler)' ./app
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^TestControlGatewayReadRevisionAndBoundedMutationReceipt$$' ./core

# Private service suites and their native backends.
test-runtime-owners: ensure-libghostty
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s ./app/internal/... ./core/internal/... ./core/remoteaccess ./tui/viewstate ./tui/placenav ./agent/planevidence ./workspace/commandrun ./workspace/docsave ./workspace/historyruntime ./workspace/projectstore ./workspace/projectcontext ./workspace/workstatus ./workspace/promptrefs ./internal/terminalvt ./workspace/terminalruntime ./workspace/transcript
	. scripts/libghostty_env.sh && go test -count=1 -timeout=90s -run '^Test(ControlTerminalRowsPagesOversizedUnicodeWithoutLosingBytes|ControlTerminalTakesControlTypesTextAndReadsLines|ControlTerminalRecoversAlternateScreenOutputByTime|TerminalOperationsDoNotWaitBehindDocumentLane|WorkspacePriorityDoesNotJumpAnotherWorkspaceOrEvictWork)$$' ./core ./insight/governor
	. scripts/libghostty_env.sh && go test -count=1 -timeout=8m ./workspace/gitrepo ./workspace/langserver

# Cache continuity is a wire and storage contract, not a live vendor hit rate.
test-request-prefix: ensure-libghostty
	. scripts/libghostty_env.sh && go test -count=1 -timeout=120s -run '^Test(ProviderReplayProofSurvivesContextEncoding|ConversationRoutingIsStableAndScoped|RequestPrefixSurvivesReopenOnEveryWire|RequestPrefixPublicationAndForkOwnership|ChildRequestPrefixSurvivesParkedReopen|ResumedSessionReopensAfterInterruptedTurn|RootReopenKeepsSettingsAndGuidanceEpoch|CompiledGuidanceReopenReusesAcceptedLedger|WorkspaceErrandBuildLabelUpdatesWithoutRebasing|RootCheckpointsFoldSettingsIntoNewSystem|CoreRestartNaturalCheckpointColdSuccessorAndOneContinuation|RegisteredProtocolsResumeKeepsTheCutRequestAsPrefix|AllWireTransitionsResumeAndContinueTheToolLoop|MCPOrderedSDKActualRootChildRequestsAndResume|TaskAcquiresSkillActivatesMCPUsesToolAndResumesPassively)$$' ./agent/provider ./agent/session ./agent/sessiondb ./agent/turnloop ./core

# Race-sensitive suite: the full repo is race-clean (2026-08-01).
test-race-tui: ensure-libghostty protocol-check
	. scripts/libghostty_env.sh && python3 scripts/test_go.py --race

# The ACP SDK is a replacement module, excluded from go test ./.... The SDK,
# the harness and the crude --acp server run with the race detector.
test-acp: ensure-libghostty
	cd third_party/acp-go-sdk && go vet ./... && go test -race -count=1 -timeout=900s ./...
	cd third_party/acp-go-sdk/cmd/generate && go vet ./... && go test -count=1 -timeout=180s ./...
	. scripts/libghostty_env.sh && go test -race -count=1 -timeout=600s ./agent/harness ./agent/acpserver ./agent/cleanroom/...

# The clean room's hostile agent in a real microsandbox virtual machine. It
# needs hardware virtualization (KVM on Linux). The test binary is also the
# program that runs in the machine, whose C library can be older than the
# host's, so it is linked statically. History import reads SQLite through cgo.
test-clean-room-vm:
	CGO_ENABLED=1 go test -c -tags 'osusergo netgo sqlite_omit_load_extension' \
		-ldflags '-linkmode external -extldflags "-static"' \
		-o "$${RUNNER_TEMP:-/tmp}/crude-cleanroom.test" ./agent/cleanroom
	CRUDE_CLEAN_ROOM_VM=1 "$${RUNNER_TEMP:-/tmp}/crude-cleanroom.test" -test.run '^TestCleanRoomInARealMachine$$' -test.v -test.timeout=30m

# The native binding is a replacement module, excluded from go test ./....
test-syntax:
	go test ./insight/syntax -count=1 -timeout=120s
	cd third_party/go-tree-sitter && go test . -count=1 -timeout=180s

# The browser client, built for the web, run in Node against a real core
# endpoint with the vendored ghostty-web terminal. Needs Node 22 or later.
test-browser: ensure-libghostty
	node --test app/testdata/voice-device.test.mjs
	. scripts/libghostty_env.sh && CRUDE_BROWSER_E2E=1 go test ./app -count=1 -timeout=5m -run '^TestBrowser'

# Neutral data/transport must not acquire a native-parser dependency. The nested
# process/transport owner is a replacement module, excluded by the root glob.
test-lsp:
	CGO_ENABLED=0 go test ./types/... ./lsp/lspclient -count=1 -timeout=90s
	cd third_party/jsonrpc2 && go test ./... -count=1 -timeout=60s
	cd third_party/powernap && go test ./pkg/lsp ./pkg/transport -count=1 -timeout=90s

# Includes the names gate: product Go code names no language, tool or server
# that the code-intelligence catalog owns (docs/reference/code-intelligence-catalog.md).
design-audit: layout-check
	./scripts/tui_design_audit.sh
	go run ./tools/namesgate
	go test ./tools/textgate
	go run ./tools/textgate

# Folder, package, file and exported-name rules (docs/reference/code-layout.md).
layout-check:
	go test -count=1 ./tools/layoutcheck

# The second run ignores tests: a function only tests call is dead code that
# gopls reports as unused, and tests would hide it.
lint: ensure-libghostty
	. scripts/libghostty_env.sh && golangci-lint run ./... && golangci-lint run --tests=false --enable-only=unused ./...

# Exported names added since DOC_BASE need doc comments. Locally the base is
# the branch's upstream (origin/master when there is none); CI passes the
# commit before the push or the pull request base.
DOC_BASE ?= $(shell git rev-parse --abbrev-ref --symbolic-full-name @{upstream} 2>/dev/null || echo origin/master)
lint-new: ensure-libghostty
	. scripts/libghostty_env.sh && golangci-lint run -c scripts/golangci-new-code.yml --new-from-rev=$(DOC_BASE) ./...

# Use the Actions schema as well as YAML syntax. Keep checks identical on hosts
# with or without optional external shell and Python linters.
workflow-check:
	go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12 -color=false -shellcheck= -pyflakes=

# The pre-push hook validates workflows before GitHub can reject their syntax.
conventions: workflow-check design-audit lint lint-new

# Run the conventions gate before every git push in this clone.
hooks:
	git config core.hooksPath .githooks
	@echo "Git now runs .githooks/pre-push (make conventions) before every push."

# Allocation regression gate against docs/reference/performance-baselines.md ceilings.
bench-gate: protocol-check
	./scripts/tui_bench_gate.sh

# Documentation acceptance gate (docs/README.md rules).
docs-check:
	bash scripts/docs_check.sh

# Local preview of the website sources in site/ (docs/guides/website.md).
site-serve:
	python3 -m http.server 8080 --directory site

# --- Windows targets (use PowerShell + zig cc) ---
libghostty-windows:
	pwsh scripts/bootstrap_libghostty.ps1

ensure-libghostty-windows:
	@if (-not (Test-Path third_party/libghostty-vt/lib/ghostty-vt-static.lib)) { pwsh scripts/bootstrap_libghostty.ps1 }

build-windows: ensure-libghostty-windows protocol-check
	. scripts/libghostty_env.ps1; go build ./...

test-tui-windows: ensure-libghostty-windows protocol-check
	. scripts/libghostty_env.ps1; go test ./tui/...
