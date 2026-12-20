//go:build !linux

package service

// prepare has nothing to make ready before the service is installed here.
func (s *Service) prepare() ([]string, error) { return nil, nil }

// InstallAsks reports whether installing puts a question to the user first:
// never here.
func (s *Service) InstallAsks() bool { return false }

// startsAt says when the service starts the server: at the user's login.
func (s *Service) startsAt() string { return "login" }
