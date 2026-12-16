package main

import (
	"fmt"
	"strings"
)

// splitting this process's flags from the installer's.
//
// `Agent_b-setup.exe --install -ApplicationDirectory C:\… -TestMode` carries
// two vocabularies: Go's flags for this mode, and the PowerShell installer's
// parameters, which are `-Name value` and would make Go's flag package choke.
// Rather than restate the installer's parameters here — where they would drift
// from the script that actually reads them — anything that is not one of this
// mode's own flags is passed through untouched.

// installModeFlags are the only flags this process interprets.
var installModeFlags = map[string]bool{
	"install":           true,
	"model":             true,
	"key":               true,
	"quiet":             true,
	"install-source":    true,
	"install-data":      true,
	"all-users":         true,
	"reopen-session":    true,
	"reopen-window":     false,
	"inspect-installer": true,
	"NoStart":           true,
	"version":           true,
	"config":            true,
	"app-root":          true,
	"data-root":         true,
	"replay":            true,
	"startup-log":       true,
	// the host window. This map is the only list of
	// flags the process interprets, so a flag missing here is silently dropped
	// before flag.Parse ever sees it - which is exactly how -window first
	// appeared to do nothing at all.
	"window": true, "installed-launch": true, "at-logon": true,
	"uninstall": true, "uninstall-worker": true, "uninstall-parent": true, "purge-data": true,
	"uninstall-registry-path": true, "start-menu-root": true, "send-to-root": true,
	"service-helper": true, "service-result": true,
}

var setupArguments = map[string]bool{
	"install": false, "model": true, "key": true, "quiet": false, "install-source": true, "install-data": true,
	"all-users": false, "reopen-session": true, "NoStart": false,
	"reopen-window":   false,
	"SourceDirectory": true, "ApplicationDirectory": true, "DataDirectory": true,
	"WorkspaceDirectory": true, "StartMenuDirectory": true, "SendToDirectory": true,
	"UninstallRegistryPath": true, "OperatorSid": true, "OperatorLocalAppData": true,
	"SeedConfiguration": true, "SigningThumbprint": true, "RegistrationSearchRoots": true,
	"AlternateBinaryRoots": true, "LegacyApplicationDirectory": true, "EmbeddedBundle": false,
	"TestMode": false, "NativeTestMode": false, "RootValidationOnly": false, "ForcePostStopVerificationFailure": false,
	"TranscriptPath": true, "ProgressFile": true, "WhatIf": false,
}

// validateSetupArguments runs before setup extracts, logs, or resolves roots.
func validateSetupArguments(arguments []string) error {
	known := make(map[string]bool, len(setupArguments))
	for name, value := range setupArguments {
		known[strings.ToLower(name)] = value
	}
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		name := strings.ToLower(flagName(argument))
		takesArgument, ok := known[name]
		if !ok || name == "version" || name == "help" {
			return fmt.Errorf("setup argument %q is not recognized; nothing was installed", argument)
		}
		if takesArgument && !strings.Contains(argument, "=") {
			if index+1 >= len(arguments) {
				return fmt.Errorf("setup argument %q needs a value; nothing was installed", argument)
			}
			index++
		}
	}
	return nil
}

// flagName reads the name out of -name, --name or --name=value; it returns ""
// for anything that is not a flag at all.
func flagName(argument string) string {
	if !strings.HasPrefix(argument, "-") || argument == "-" || argument == "--" {
		return ""
	}
	name := strings.TrimLeft(argument, "-")
	if index := strings.Index(name, "="); index >= 0 {
		name = name[:index]
	}
	return name
}

// Installed batch callers can retain the old script spelling. Never silently
// discard a root override and fall back to a different installation's data.
func installedFlagArgs(arguments []string) ([]string, error) {
	installed := false
	for _, argument := range arguments {
		installed = installed || flagName(argument) == "installed-launch"
	}
	if !installed {
		return arguments, nil
	}
	aliases := map[string]string{"applicationdirectory": "app-root", "rootdirectory": "app-root", "datadirectory": "data-root", "configpath": "config", "sessionid": "reopen-session", "atlogon": "at-logon"}
	result := make([]string, 0, len(arguments))
	for i := 0; i < len(arguments); i++ {
		name := flagName(arguments[i])
		switch strings.ToLower(name) {
		case "detached", "nopause", "console":
			continue
		case "nobrowser":
			result = append(result, "-window=false")
			continue
		}
		argument := arguments[i]
		if replacement, ok := aliases[strings.ToLower(name)]; ok {
			argument = "-" + replacement
			if _, value, found := strings.Cut(arguments[i], "="); found {
				argument += "=" + value
			}
			name = replacement
		}
		if !installModeFlags[name] {
			return nil, fmt.Errorf("installed launch argument %q is not recognized; nothing was started", arguments[i])
		}
		result = append(result, argument)
		if takesValue(name) && !strings.Contains(argument, "=") {
			if i+1 == len(arguments) {
				return nil, fmt.Errorf("installed launch argument %q needs a value", argument)
			}
			i++
			result = append(result, arguments[i])
		}
	}
	return result, nil
}

// takesValue is true for this mode's flags that are followed by a value.
func takesValue(name string) bool {
	switch name {
	case "model", "key", "install-source", "install-data", "reopen-session", "inspect-installer", "config", "app-root", "data-root", "replay", "startup-log", "uninstall-parent", "uninstall-registry-path", "start-menu-root", "send-to-root", "service-helper", "service-result":
		return true
	}
	return false
}

// installFlagArgs is the subset Go's flag package should see.
func installFlagArgs(arguments []string) []string {
	kept := []string{}
	for index := 0; index < len(arguments); index++ {
		name := flagName(arguments[index])
		if name == "" || !installModeFlags[name] {
			continue
		}
		kept = append(kept, arguments[index])
		if takesValue(name) && !strings.Contains(arguments[index], "=") && index+1 < len(arguments) {
			index++
			kept = append(kept, arguments[index])
		}
	}
	return kept
}

// installPassthrough is everything else, in order: the installer's own
// parameters and their values.
func installPassthrough(arguments []string) []string {
	passed := []string{}
	for index := 0; index < len(arguments); index++ {
		name := flagName(arguments[index])
		if name != "" && installModeFlags[name] {
			if takesValue(name) && !strings.Contains(arguments[index], "=") && index+1 < len(arguments) {
				index++
			}
			continue
		}
		passed = append(passed, arguments[index])
	}
	return passed
}
