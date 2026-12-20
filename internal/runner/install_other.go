//go:build !windows

package runner

func Install(owner, account string) error     { return unavailable }
func Grant(path string) (func() error, error) { return nil, unavailable }

func Remove() error { return unavailable }

func Update(string, string) error { return unavailable }
