#!/bin/sh
# Inside the emulator step of phone-test.yml: one command, as the emulator
# action runs every line of its script in a shell of its own.
set -e
adb install -r app-debug.apk
adb shell settings put system screen_off_timeout 1800000
# the emulator's own apps may hang while it starts; phone.mjs looks for ours in the log
adb shell settings put global hide_error_dialogs 1
sleep 15
status=0
timeout 1100 node scripts/test/phone.mjs || status=$?
exit $status
