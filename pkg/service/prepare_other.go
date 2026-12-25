//go:build !linux

package service

import "github.com/ysmood-org/tm/pkg/proto"

// prepare has nothing to make ready before the service is installed here.
func (s *Service) prepare() ([]string, error) { return nil, nil }

// supported has nothing to say here that Status doesn't.
func (s *Service) supported() error { return nil }

// lingerForAnother has nothing to turn on here.
func (s *Service) lingerForAnother(string) (out proto.ServiceInstalled, turned bool, err error) {
	return out, false, nil
}

// InstallAsks reports whether installing puts a question to the user first:
// never here.
func (s *Service) InstallAsks() bool { return false }

// startsAt says when the service starts the server: at the user's login.
func (s *Service) startsAt() string { return proto.AtLogin }
