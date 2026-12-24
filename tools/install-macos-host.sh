#!/bin/sh
# Install or replace a verified arm64 agent_b headless executable for the current user.
set -eu
umask 077
if [ "$#" -ne 1 ] || [ ! -f "$1" ]; then
    printf '%s\n' 'Usage: install-macos-host.sh /path/to/agentb' >&2
    exit 1
fi
source=$1
root="$HOME/Library/Application Support/agentb"
label=com.agentb.host
jobdir="$HOME/Library/LaunchAgents"
job="$jobdir/$label.plist"
domain="gui/$(id -u)"
mkdir -p "$root/bin" "$jobdir"
chmod 700 "$root" "$root/bin"
# Stage the executable before stopping an existing job.
staging=$(mktemp "$root/bin/.agentb.XXXXXXXX")
plist=$(mktemp "$jobdir/.agentb.XXXXXXXX")
trap 'rm -f "$staging" "$plist"' EXIT HUP INT TERM
install -m 700 "$source" "$staging"
plutil -create xml1 "$plist"
plutil -insert Label -string "$label" "$plist"
plutil -insert ProgramArguments -array "$plist"
plutil -insert ProgramArguments.0 -string "$root/bin/agentb" "$plist"
plutil -insert RunAtLoad -bool YES "$plist"
plutil -insert KeepAlive -bool YES "$plist"
plutil -insert Umask -integer 63 "$plist"
plutil -insert WorkingDirectory -string "$root" "$plist"
plutil -insert StandardOutPath -string "$root/bootstrap.log" "$plist"
plutil -insert StandardErrorPath -string "$root/host.log" "$plist"
plutil -lint "$plist"
touch "$root/bootstrap.log" "$root/host.log"
chmod 600 "$root/bootstrap.log" "$root/host.log"
if launchctl print "$domain/$label" >/dev/null 2>&1; then
    launchctl bootout "$domain/$label"
fi
mv -f "$staging" "$root/bin/agentb"
mv -f "$plist" "$job"
launchctl bootstrap "$domain" "$job"
printf '%s\n' 'agent_b is installed. The private bootstrap URL is in the last line of bootstrap.log in the data directory.'
