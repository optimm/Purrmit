//go:build (!darwin || ios) && (!linux || android)

package credentialpolicy

func (store) load(string) (*Policy, error) { return nil, ErrUnavailable }
func (store) save(Policy) error            { return ErrUnavailable }
func (store) remove(string) error          { return ErrUnavailable }
