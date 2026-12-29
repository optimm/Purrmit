//go:build (!darwin || ios) && (!linux || android)

package agentprofile

func List() ([]Profile, error)     { return nil, ErrUnavailable }
func Load(string) (Profile, error) { return Profile{}, ErrUnavailable }
func Create(Profile) error         { return ErrUnavailable }
func Delete(string) error          { return ErrUnavailable }
