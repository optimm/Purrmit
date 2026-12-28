package control

import "slices"

const (
	overviewLimit     = 10
	overviewCallLimit = 16
)

func (s *Service) overview() (Response, error) {
	if s.blocked {
		return Response{}, errHistory
	}
	pending, more := s.plans.Pending(s.policy, s.now(), overviewLimit)
	versions := make([]int, 0, len(s.grants))
	for version := range s.grants {
		versions = append(versions, version)
	}
	slices.Sort(versions)
	slices.Reverse(versions)
	count := min(len(versions), overviewLimit)
	overview := &Overview{
		Policy:         s.policy.Clone(),
		Credential:     s.credential(),
		Profiles:       append([]Profile{}, s.state.Profiles...),
		Pending:        pending,
		Grants:         make([]GrantSummary, 0, count),
		RuntimeEnabled: s.runner != nil,
		More:           more || count < len(versions),
	}
	for _, version := range versions[:count] {
		grant, err := s.readGrant(version, false)
		if err != nil {
			s.blocked = true
			return Response{}, errHistory
		}
		if calls := grant.Receipt.Calls; len(calls) > overviewCallLimit {
			grant.Receipt.Calls = slices.Clone(calls[len(calls)-overviewCallLimit:])
			overview.More = true
		}
		overview.Grants = append(overview.Grants, grant)
	}
	return Response{Overview: overview}, nil
}
