package control

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/optimm/Purrmit/internal/plan"
)

const profileLimit = 16

func (s *Service) credential() string {
	if s.app == nil {
		return "offline"
	}
	return strconv.FormatInt(s.app.AppID, 10)
}

func (s *Service) validProfile(profile Profile) bool {
	return plan.ValidProfileName(profile.Name) && profile.Credential == s.credential() &&
		profile.Minutes > 0 && profile.Minutes <= int(s.policy.MaxDuration/time.Minute) &&
		profile.Cap > 0 && profile.Cap <= s.policy.MaxCap
}

func (s *Service) validProfiles(profiles []Profile) bool {
	if len(profiles) > profileLimit {
		return false
	}
	for i, profile := range profiles {
		if !s.validProfile(profile) || (i > 0 && profiles[i-1].Name >= profile.Name) {
			return false
		}
	}
	return true
}

func (s *Service) createProfile(profile Profile) (Response, error) {
	if s.blocked {
		return Response{}, errHistory
	}
	profiles := s.state.Profiles
	index, found := findProfile(profiles, profile.Name)
	if found || len(profiles) >= profileLimit || !s.validProfile(profile) {
		return Response{}, errPolicy
	}
	return s.saveProfiles(slices.Insert(slices.Clone(profiles), index, profile))
}

func (s *Service) deleteProfile(name string) (Response, error) {
	if s.blocked {
		return Response{}, errHistory
	}
	profiles := s.state.Profiles
	index, found := findProfile(profiles, name)
	if !found {
		return Response{}, errPolicy
	}
	return s.saveProfiles(slices.Delete(slices.Clone(profiles), index, index+1))
}

func (s *Service) saveProfiles(profiles []Profile) (Response, error) {
	response, err := s.overview()
	if err != nil {
		return Response{}, err
	}
	next := s.state
	next.Profiles = profiles
	if err := s.save(next); err != nil {
		s.blocked = true
		return Response{}, errHistory
	}
	response.Overview.Profiles = append([]Profile{}, profiles...)
	return response, nil
}

func (s *Service) permitsProfilePreview(req Request) bool {
	if req.ProfileName == "" {
		return true
	}
	index, found := findProfile(s.state.Profiles, req.ProfileName)
	if !found {
		return false
	}
	profile := s.state.Profiles[index]
	return profile.Credential == s.credential() && profile.HumanOnly == req.HumanOnly && (profile.Checks || !req.Checks) &&
		req.Duration <= time.Duration(profile.Minutes)*time.Minute && req.Cap <= profile.Cap
}

func findProfile(profiles []Profile, name string) (int, bool) {
	return slices.BinarySearchFunc(profiles, name, func(profile Profile, name string) int {
		return strings.Compare(profile.Name, name)
	})
}
