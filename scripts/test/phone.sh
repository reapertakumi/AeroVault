#!/bin/sh
# Inside the emulator step of phone-test.yml: one command, as the emulator
# action runs every line of its script in a shell of its own.
set -e
adb install -r app-debug.apk
adb shell settings put system screen_off_timeout 1800000
status=0
timeout 1100 node scripts/test/phone.mjs || status=$?
exit $status
