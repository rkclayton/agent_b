//go:build !windows

package runner

func Install(owner, account string, verify func(string) error) error { return unavailable }
func Grant(path string) (func() error, error)                        { return nil, unavailable }
func Remove() error                                                  { return unavailable }
func Update(owner, account string, verify func(string) error) error  { return unavailable }
