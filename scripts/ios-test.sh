#!/bin/sh
# Runs the iOS tests the way CI does, with a self-explaining failure:
# every phase's outcome — and on failure its output tail — goes to
# stdout and, under GitHub Actions, to the step summary, which the run
# page shows without authentication. A red run should say why.
#
# Phases: bind the framework, generate the project, pick a simulator,
# run the tests, leave the simulator as it was found.
set -u
cd "$(dirname "$0")/.."
mkdir -p .build

# xcodebuild needs the full Xcode. The Makefile picks DEVELOPER_DIR for
# plain shells; this script must behave the same when it is run directly.
if ! xcodebuild -version >/dev/null 2>&1; then
	export DEVELOPER_DIR=$(ls -d /Applications/Xcode*.app/Contents/Developer 2>/dev/null | head -1)
fi

SUMMARY="${GITHUB_STEP_SUMMARY:-}"

note() {
	printf '%s\n' "$1"
	if [ -n "$SUMMARY" ]; then
		printf '%s\n\n' "$1" >> "$SUMMARY" || true
	fi
}

# dump <logfile> — on failure, show the tail where a person can read it:
# the step summary (run page) and, as a ::error workflow command, a
# check-run annotation, which the public API exposes without
# authentication.
#
# The failing lines go first, then the tail. Both are cut from their
# end, not their start: a failure is at the end of the log, and an
# annotation holds only a few kilobytes.
dump() {
	logfile=$1
	failures=$(grep -E 'error:|failed \(|Restarting after unexpected exit|crashed|Test session results' "$logfile" 2>/dev/null | tr -d '\r' | tail -c 1500)
	tail_text=$(tail -60 "$logfile" 2>/dev/null | tr -d '\r' | tail -c 2000)
	if [ -n "$failures" ]; then
		tail_text=$(printf 'Failing lines:\n%s\n\nLast lines:\n%s' "$failures" "$tail_text")
	fi
	if [ -n "$SUMMARY" ]; then
		{
			echo '```'
			printf '%s\n' "$tail_text"
			echo '```'
		} >> "$SUMMARY" || true
	fi
	if [ -n "$tail_text" ]; then
		printf '::error::%s\n' "$(printf '%s' "$tail_text" | awk '{printf "%s%%0A", $0}')"
	fi
}

note "## make ios-test"
XB_VERSION=$(xcodebuild -version 2>&1 | head -1)
XG_VERSION=$(xcodegen --version 2>&1 | head -1)
note "- xcodebuild: $XB_VERSION"
note "- xcodegen: $XG_VERSION"
printf '::notice::xcodebuild %s; xcodegen %s\n' "$XB_VERSION" "$XG_VERSION"

note "### bind the framework"
if ! make ios-framework > .build/ios-framework.log 2>&1; then
	note "FAILED"
	dump .build/ios-framework.log
	exit 1
fi
note "ok"

note "### generate the project"
if ! xcodegen generate > .build/xcodegen.log 2>&1; then
	note "FAILED"
	dump .build/xcodegen.log
	exit 1
fi
note "ok"

# Pick a concrete simulator: an explicit override wins (SYNK_IOS_UDID),
# then prefer an iPhone that is not already booted (this machine runs
# other work), fall back to any iPhone, and say so.
UDID="${SYNK_IOS_UDID:-}"
if [ -z "$UDID" ]; then
	UDID=$(xcrun simctl list devices available 2>/dev/null | awk -F'[()]' '/iPhone/ && !/Booted/{ print $2; exit }')
fi
if [ -z "$UDID" ]; then
	UDID=$(xcrun simctl list devices available 2>/dev/null | awk -F'[()]' '/iPhone/{ print $2; exit }')
fi
if [ -z "$UDID" ]; then
	note "### no iOS simulator is available"
	note '```'
	if [ -n "$SUMMARY" ]; then
		xcrun simctl list devices available 2>&1 | head -40 >> "$SUMMARY" || true
	else
		xcrun simctl list devices available 2>&1 | head -40
	fi
	note '```'
	exit 1
fi
WAS_BOOTED=$(xcrun simctl list devices 2>/dev/null | awk -F'[()]' -v u="$UDID" 'index($0,u) && /Booted/{print "y"; exit}')
note "### tests on iOS simulator $UDID (was booted before: ${WAS_BOOTED:-no})"

# Boot the simulator, and wait until it has finished, before xcodebuild
# installs the app. Left to xcodebuild, the install can land while the
# system's services are still starting, which is the likely reason the
# system sometimes answered "no provider" for the File Provider extension
# for as long as the test asked.
if ! xcrun simctl bootstatus "$UDID" -b > .build/ios-boot.log 2>&1; then
	note "the simulator didn't finish booting"
	dump .build/ios-boot.log
	if [ -z "$WAS_BOOTED" ]; then
		xcrun simctl shutdown "$UDID" >/dev/null 2>&1 || true
	fi
	exit 1
fi

LOG=.build/ios-test-output.log
xcodebuild -project Synk.xcodeproj -scheme Synk-iOS \
	-destination "id=$UDID" test CODE_SIGN_IDENTITY=- \
	-derivedDataPath .build/ios > "$LOG" 2>&1
STATUS=$?
# How long the system took to register the File Provider domain and to
# answer its signal, as the test measured it.
grep -h 'zsynk-timing: ' "$LOG" 2>/dev/null | sed 's/.*zsynk-timing: //' | tr -d '\r' | while IFS= read -r line; do
	note "- $line"
done
if [ "$STATUS" -ne 0 ]; then
	note "xcodebuild exited $STATUS — last 60 lines:"
	dump "$LOG"
	# Whether the system knows the File Provider extension, for a run in
	# which it answered that there was no provider.
	FP=$(xcrun simctl spawn "$UDID" pluginkit -m -A -v -i com.bristleconeit.zsynk.fileprovider 2>&1 | tr '\n' ' ' | cut -c1-400)
	note "- pluginkit on the simulator: ${FP:-nothing}"
	# What the system's File Provider service said meanwhile. pluginkit has
	# listed the extension in a run where the service found no provider for
	# half a minute, so only its own log can say why.
	if grep -q 'NSFileProviderErrorDomain' "$LOG"; then
		FPLOG=.build/ios-fileprovider.log
		xcrun simctl spawn "$UDID" log show --last 5m --info --debug --style compact \
			--predicate 'process == "fileproviderd" OR (process == "pkd" AND eventMessage CONTAINS "zsynk")' \
			> "$FPLOG" 2>&1 || true
		note "- the File Provider service logged $(wc -l < "$FPLOG" | tr -d ' ') lines; those about zSynk, and errors:"
		grep -i -E 'zsynk|provider.*not found|-2014|-2001| E  *fileproviderd' "$FPLOG" | cut -c1-400 | head -150
	fi
else
	note "ok"
fi

if [ -z "$WAS_BOOTED" ]; then
	xcrun simctl shutdown "$UDID" >/dev/null 2>&1 || true
fi
exit "$STATUS"
