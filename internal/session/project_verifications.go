package session

import "harness/internal/memory"

func (s *Session) NoteProjectVerification(proof memory.Prerequisite) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s.nextProjectVerification % len(s.projectVerifications)
	s.projectVerifications[at] = proof
	s.nextProjectVerification = (at + 1) % len(s.projectVerifications)
}

func (s *Session) ProjectVerification(evidence string) (memory.Prerequisite, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if evidence == "latest" {
		at := (s.nextProjectVerification + len(s.projectVerifications) - 1) % len(s.projectVerifications)
		proof := s.projectVerifications[at]
		return proof, proof.Evidence != ""
	}
	for _, proof := range s.projectVerifications {
		if proof.Evidence != "" && proof.Evidence == evidence {
			return proof, true
		}
	}
	return memory.Prerequisite{}, false
}
