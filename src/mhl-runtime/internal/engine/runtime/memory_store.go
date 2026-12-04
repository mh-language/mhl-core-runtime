package runtime

import "sync"

// MemoryStateStore is a session-scoped StateStore for ephemeral runs.
type MemoryStateStore struct {
	mu          sync.Mutex
	checkpoints map[string]*Checkpoint
	results     map[string]map[string]any
}

// NewMemoryStateStore returns an empty checkpoint store.
func NewMemoryStateStore() *MemoryStateStore {
	return &MemoryStateStore{
		checkpoints: map[string]*Checkpoint{},
		results:     map[string]map[string]any{},
	}
}

// Load returns the saved checkpoint for a pipeline.
func (s *MemoryStateStore) Load(pipeline string) (*Checkpoint, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp, ok := s.checkpoints[pipeline]
	return cp, ok, nil
}

// Save keeps the checkpoint for its pipeline.
func (s *MemoryStateStore) Save(cp *Checkpoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkpoints[cp.Pipeline] = cp
	return nil
}

// Clear removes a pipeline checkpoint.
func (s *MemoryStateStore) Clear(pipeline string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.checkpoints, pipeline)
	return nil
}

// WriteResult keeps a finished pipeline result.
func (s *MemoryStateStore) WriteResult(pipeline string, vars map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.results[pipeline] = vars
	return nil
}

// MemoryLoopStateStore keeps loop checkpoints for an ephemeral session.
type MemoryLoopStateStore struct {
	mu          sync.Mutex
	checkpoints map[string]*LoopCheckpoint
}

// NewMemoryLoopStateStore returns an empty loop checkpoint store.
func NewMemoryLoopStateStore() *MemoryLoopStateStore {
	return &MemoryLoopStateStore{checkpoints: make(map[string]*LoopCheckpoint)}
}

// Load returns the loop checkpoint with its runtime values restored.
func (s *MemoryLoopStateStore) Load(loop string) (*LoopCheckpoint, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	saved, ok := s.checkpoints[loop]
	if !ok {
		return nil, false, nil
	}
	cp := *saved
	if err := cp.Rehydrate(); err != nil {
		return nil, false, err
	}
	return &cp, true, nil
}

// Save stores a copy in checkpoint form.
func (s *MemoryLoopStateStore) Save(cp *LoopCheckpoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkpoints[cp.Loop] = cp.Redacted()
	return nil
}
