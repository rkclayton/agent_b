package agent

import "syscall"

// accessDenied36d is the error a save into a read-only settings file returns here.
var accessDenied36d error = syscall.ERROR_ACCESS_DENIED
