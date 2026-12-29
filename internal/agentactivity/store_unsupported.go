//go:build (!darwin || ios) && (!linux || android)

package agentactivity

func Start(Session) (string, error)     { return "", ErrUnavailable }
func Check(string) error                { return ErrUnavailable }
func Begin(string) error                { return ErrUnavailable }
func Finish(string, bool, string) error { return ErrUnavailable }
func Revoke(string) error               { return ErrUnavailable }
func End(string, string) error          { return ErrUnavailable }
func List() ([]Session, error)          { return nil, ErrUnavailable }
