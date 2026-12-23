//go:build !linux && !darwin

package hostplatform

import "context"

// ReadSpecs is empty on Windows: the capability script there already reads them.
func ReadSpecs(context.Context) Specs { return Specs{} }
