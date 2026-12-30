package provider

import (
	"context"
	"strings"
	"sync"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type memberDirectoryStore struct {
	client         *kimchiapi.Client
	organizationID string

	readMu  sync.Mutex
	writeMu sync.Mutex
	mu      sync.Mutex
	cached  *kimchiapi.MemberDirectory
	static  *kimchiapi.MemberDirectory

	planMu                 sync.Mutex
	plannedMemberRemovals  map[string]struct{}
	plannedMemberAdditions map[string]struct{}
}

func newMemberDirectoryStore(client *kimchiapi.Client, organizationID string) *memberDirectoryStore {
	return &memberDirectoryStore{client: client, organizationID: organizationID}
}

// notePlannedMember reports a conflicting addition or removal. The maps live
// only as long as the provider configuration for one Terraform command.
func (s *memberDirectoryStore) notePlannedMember(email string, removing bool) bool {
	email = strings.ToLower(email)
	s.planMu.Lock()
	defer s.planMu.Unlock()
	if s.plannedMemberRemovals == nil {
		s.plannedMemberRemovals = make(map[string]struct{})
		s.plannedMemberAdditions = make(map[string]struct{})
	}
	planned := s.plannedMemberAdditions
	opposite := s.plannedMemberRemovals
	if removing {
		planned, opposite = opposite, planned
	}
	_, conflict := opposite[email]
	planned[email] = struct{}{}
	return conflict
}

func (s *memberDirectoryStore) load(ctx context.Context) (*kimchiapi.MemberDirectory, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	s.mu.Lock()
	cached := s.cached
	s.mu.Unlock()
	if cached != nil {
		return cached, nil
	}
	return s.reloadLocked(ctx)
}

func (s *memberDirectoryStore) reloadLocked(ctx context.Context) (*kimchiapi.MemberDirectory, error) {
	s.mu.Lock()
	previous := s.cached
	if previous == nil {
		previous = s.static
	}
	s.mu.Unlock()
	directory, err := s.client.RefreshMemberDirectory(ctx, s.organizationID, previous)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cached = directory
	s.static = directory
	s.mu.Unlock()
	return directory, nil
}

func (s *memberDirectoryStore) invalidate() {
	s.mu.Lock()
	s.cached = nil
	s.mu.Unlock()
}

func (s *memberDirectoryStore) lockWrite(ctx context.Context) (*kimchiapi.MemberDirectory, error) {
	s.writeMu.Lock()
	s.readMu.Lock()
	s.invalidate()
	directory, err := s.reloadLocked(ctx)
	if err != nil {
		s.readMu.Unlock()
		s.writeMu.Unlock()
		return nil, err
	}
	return directory, nil
}

func (s *memberDirectoryStore) wrote() {
	s.invalidate()
}

func (s *memberDirectoryStore) unlockWrite() {
	s.invalidate()
	s.readMu.Unlock()
	s.writeMu.Unlock()
}

func (s *memberDirectoryStore) refreshAfterWrite(ctx context.Context) (*kimchiapi.MemberDirectory, error) {
	s.wrote()
	return s.reloadLocked(ctx)
}
