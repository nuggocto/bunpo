#!/usr/bin/env bash
# Regenerates the golden JUnit reports from the real runners. Afterwards run
# `go test ./internal/junit -update` and review the diff.
# Pass runner names to regenerate a subset (default: all).
# Needs python3, npm, gem, bun, go, and (for container runners) docker; installs
# only into the work directory.
set -euo pipefail

PYTEST=9.2.0
JEST=30.5.2
JEST_JUNIT=17.0.0
VITEST=5.1.1
PLAYWRIGHT=1.65.1
RSPEC=3.13.2
RSPEC_JUNIT=0.8.0
# RSpec needs erb, which some Ruby packages leave out.
ERB=6.0.7
BUN=1.4.5
MINITEST=6.1.0
MINITEST_REPORTERS=1.8.0
CYPRESS_IMAGE=cypress/included:16.5.0
PHP_IMAGE=php:8.4.28-cli-trixie
PHPUNIT=12.5.45
PHPUNIT_SHA256=2223380a477aef6b2ad4dc87d587710bbb608d53f027f2b0210e35cf246c6e72
MAVEN_IMAGE=maven:3.9.16-eclipse-temurin-21-noble
DOTNET_IMAGE=mcr.microsoft.com/dotnet/sdk:10.0.404-noble
DART_IMAGE=dart:3.14.2-sdk
SWIFT_IMAGE=swift:6.4.3-noble

here=$(cd "$(dirname "$0")" && pwd)
# A fixed path keeps home directories out of absolute paths in the reports.
work=/tmp/bunpo-fixtures

prepare() {
	rm -rf "${work:?}/$1"
	mkdir -p "$work/$1"
	cp -R "$here/$1/suite/." "$work/$1/"
	cd "$work/$1"
}

# Every suite fails on purpose, so keep checks for the report instead of the
# exit status, and scrubs host names and time zones.
keep() {
	test -s "$work/$1/report.xml" || { echo "$1 wrote no report" >&2; exit 1; }
	sed -E -e 's/hostname="[^"]*"/hostname=""/g' \
		-e 's/timestamp="[^"]*"/timestamp="2026-01-01T00:00:00"/g' \
		"$work/$1/report.xml" >"$here/$1/report.xml"
	echo "$1: $here/$1/report.xml"
}

keep_lines() {
	test -s "$work/$1/bunpo-times.txt" || { echo "$1 wrote no report" >&2; exit 1; }
	cp "$work/$1/bunpo-times.txt" "$here/$1/bunpo-times.txt"
	echo "$1: $here/$1/bunpo-times.txt"
}

docker_run() {
	local runner=$1 image=$2 script=$3
	shift 3
	mkdir -p "$work/.home"
	docker run --rm --init --entrypoint "" \
		"$@" \
		-u "$(id -u):$(id -g)" \
		-e "HOME=$work/.home" \
		-v "$work:$work" \
		-w "$work/$runner" \
		"$image" bash --noprofile --norc -eo pipefail -c "$script"
}

npm_install() {
	npm install --no-audit --no-fund --no-save --silent "$@"
}

# Refuse to use a symlink, a directory owned by another user, or one writable
# by group or others, because tools installed into /tmp/bunpo-fixtures are run.
if [ ! -e "$work" ] && [ ! -L "$work" ]; then
	mkdir -m 700 "$work"
fi
if [ -L "$work" ] || [ ! -d "$work" ] || [ ! -O "$work" ]; then
	echo "refusing to use $work: must be a real directory owned by the current user" >&2
	exit 1
fi
mode=$(stat -c '%a' "$work" 2>/dev/null || stat -f '%Lp' "$work")
if (( (8#$mode & 8#022) != 0 )); then
	echo "refusing to use $work: mode $mode is writable by group or others" >&2
	exit 1
fi

selected=("$@")
want() {
	if [ "${#selected[@]}" -eq 0 ]; then
		return 0
	fi
	local name
	for name in "${selected[@]}"; do
		if [ "$name" = "$1" ]; then
			return 0
		fi
	done
	return 1
}

want_container() {
	want "$1" || return 1
	if ! command -v docker >/dev/null 2>&1; then
		if [ "${#selected[@]}" -eq 0 ]; then
			echo "$1: docker not found; skipping container runner" >&2
			return 1
		fi
		echo "$1: docker is required for container runners" >&2
		exit 1
	fi
}

if want pytest; then
	prepare pytest
	python3 -m venv "$work/.venv"
	"$work/.venv/bin/pip" install --quiet "pytest==$PYTEST"
	"$work/.venv/bin/pytest" tests -o junit_family=xunit1 --junitxml=report.xml >/dev/null || true
	keep pytest
fi

if want jest; then
	prepare jest
	npm_install "jest@$JEST" "jest-junit@$JEST_JUNIT"
	JEST_JUNIT_OUTPUT_NAME=report.xml JEST_JUNIT_ADD_FILE_ATTRIBUTE=true \
		npx jest --ci --reporters=default --reporters=jest-junit >/dev/null 2>&1 || true
	keep jest
fi

if want vitest; then
	prepare vitest
	npm_install "vitest@$VITEST"
	npx vitest run >/dev/null 2>&1 || true
	keep vitest
fi

if want playwright; then
	prepare playwright
	npm_install "@playwright/test@$PLAYWRIGHT"
	npx playwright test >/dev/null 2>&1 || true
	keep playwright
fi

if want rspec; then
	prepare rspec
	gems="$work/.gems"
	gem install --install-dir "$gems" --no-document --silent \
		"erb:$ERB" "rspec:$RSPEC" "rspec_junit_formatter:$RSPEC_JUNIT"
	GEM_HOME="$gems" GEM_PATH="$gems:$(gem env gempath)" "$gems/bin/rspec" \
		--require rspec_junit_formatter --format RspecJunitFormatter --out report.xml >/dev/null || true
	keep rspec
fi

if want bun; then
	got_bun=$(bun --version)
	if [ "$got_bun" != "$BUN" ]; then
		echo "bun: found version $got_bun, want $BUN" >&2
		exit 1
	fi
	prepare bun
	bun test --reporter=junit --reporter-outfile=report.xml >/dev/null 2>&1 || true
	keep bun
fi

if want minitest; then
	prepare minitest
	gems="$work/.gems"
	gem install --install-dir "$gems" --no-document --silent \
		"minitest:$MINITEST" "minitest-reporters:$MINITEST_REPORTERS"
	GEM_HOME="$gems" GEM_PATH="$gems:$(gem env gempath)" ruby -Ilib:test -rminitest/autorun -rminitest/reporters \
		-e 'Minitest::Reporters.use! Minitest::Reporters::JUnitReporter.new("junit", true, single_file: true); ARGV.each { |f| require File.expand_path(f) }; ARGV.clear' \
		-- test/fast_test.rb test/slow_test.rb test/sub/fails_test.rb test/sub/skips_test.rb >/dev/null || true
	mv junit/TEST-minitest.xml report.xml
	keep minitest
fi

if want_container cypress; then
	prepare cypress
	docker_run cypress "$CYPRESS_IMAGE" \
		'npx cypress run --browser chrome >/dev/null 2>&1 || true'
	keep_lines cypress
fi

if want_container phpunit; then
	prepare phpunit
	phar="$work/.phpunit/phpunit-$PHPUNIT.phar"
	mkdir -p "$work/.phpunit"
	if [ ! -f "$phar" ] || [ "$(sha256sum "$phar" | awk '{print $1}')" != "$PHPUNIT_SHA256" ]; then
		curl -fsSL -o "$phar" "https://phar.phpunit.de/phpunit-$PHPUNIT.phar"
		got_sha=$(sha256sum "$phar" | awk '{print $1}')
		if [ "$got_sha" != "$PHPUNIT_SHA256" ]; then
			rm -f "$phar"
			echo "phpunit: sha256 mismatch: got $got_sha, want $PHPUNIT_SHA256" >&2
			exit 1
		fi
		chmod +x "$phar"
	fi
	docker_run phpunit "$PHP_IMAGE" \
		"\"$phar\" --log-junit report.raw.xml -- tests/FastTest.php tests/SlowTest.php tests/Sub/FailsTest.php tests/Sub/SkipsTest.php >/dev/null 2>&1 || true
		php -r 'file_put_contents(\"report.xml\", str_replace(\"file=\\\"\" . htmlspecialchars(getcwd() . DIRECTORY_SEPARATOR, ENT_XML1 | ENT_COMPAT, \"UTF-8\"), \"file=\\\"\", file_get_contents(\"report.raw.xml\")));'"
	keep phpunit
fi

if want_container java; then
	prepare java
	mkdir -p "$work/.m2"
	docker_run java "$MAVEN_IMAGE" \
		"mvn -B -q -Dmaven.repo.local=\"$work/.m2\" test >/dev/null 2>&1 || true
		shopt -s nullglob
		xmls=(target/surefire-reports/TEST-*.xml)
		if [ \"\${#xmls[@]}\" -gt 0 ]; then
			{
				printf '<testsuites>\n'
				for f in \"\${xmls[@]}\"; do
					sed -e 's/^<?xml[^?]*?>//' -e 's/classname=\"\\([^\$\"]*\\)\\\$[^\"]*\"/classname=\"\\1\"/g' \"\$f\"
				done
				printf '</testsuites>\n'
			} > report.xml
		fi"
	# Drop the Surefire <properties> dump (JDK/OS/classpath noise) from the golden.
	sed '/<properties>/,/<\/properties>/d' "$work/java/report.xml" > "$work/java/report.clean.xml"
	mv "$work/java/report.clean.xml" "$work/java/report.xml"
	keep java
fi

if want_container csharp; then
	prepare csharp
	mkdir -p "$work/.nuget"
	docker_run csharp "$DOTNET_IMAGE" \
		"DOTNET_CLI_HOME=\"$work/.home\" NUGET_PACKAGES=\"$work/.nuget\" \
		DOTNET_SKIP_FIRST_TIME_EXPERIENCE=1 DOTNET_CLI_TELEMETRY_OPTOUT=1 \
		dotnet test --logger \"junit;LogFilePath=$work/csharp/report.xml\" >/dev/null 2>&1 || true"
	keep csharp
fi

if want_container dart; then
	prepare dart
	mkdir -p "$work/.pub-cache"
	docker_run dart "$DART_IMAGE" \
		"PUB_CACHE=\"$work/.pub-cache\" dart pub get >/dev/null
		PUB_CACHE=\"$work/.pub-cache\" dart test --file-reporter=json:dart-report.json -- test/fast_test.dart test/slow_test.dart test/sub/fails_test.dart test/sub/skips_test.dart >/dev/null 2>&1 || true
		dart tool/bunpo_times.dart dart-report.json bunpo-times.txt"
	keep_lines dart
fi

if want go; then
	prepare go
	mkdir -p tool
	cp "$here/../../../scripts/bunpo_times.go" tool/bunpo_times.go
	go test -count=1 -json example.com/sample/pkg/fast example.com/sample/pkg/slow example.com/sample/pkg/sub/fails example.com/sample/pkg/sub/skips \
		| go run tool/bunpo_times.go bunpo-times.txt >/dev/null || true
	keep_lines go
fi

if want_container swift; then
	prepare swift
	# The Swift fixture has no external dependencies, so --network=none avoids
	# creating bridge interfaces while keeping the container offline.
	docker_run swift "$SWIFT_IMAGE" \
		'swift test --parallel --xunit-output xunit.xml >/dev/null 2>&1 || true
		xmls=()
		for f in xunit.xml xunit-swift-testing.xml; do
			[ -f "$f" ] && xmls+=("$f")
		done
		if [ "${#xmls[@]}" -gt 0 ]; then
			{
				printf "<testsuites>\n"
				for f in "${xmls[@]}"; do
					sed -E \
						-e "s/^<\?xml[^?]*\?>//" \
						-e "s|<testsuites[^>]*/>||g" \
						-e "s|<testsuites[^>]*>||g" \
						-e "s|</testsuites>||g" \
						-e "s/classname=\"([^\"\.]+\\.[^\"\.]+)\\.[^\"]*\"/classname=\"\\1\"/g" "$f"
				done
				printf "</testsuites>\n"
			} > report.xml
		fi' \
		--network=none
	keep swift
fi
