package booking

// Boundary is a moment in the life of a payment job. A worker that dies between
// two of them leaves a different mess behind each time.
type Boundary string

const (
	Leased      Boundary = "leased"      // the job is taken, the provider has not been asked
	Answered    Boundary = "answered"    // the provider has acted, booking has stored nothing
	Uncommitted Boundary = "uncommitted" // everything is written, nothing is committed
	Committed   Boundary = "committed"   // the result is stored, the worker has not moved on
)

// At reports that a job got to a boundary. It does nothing unless a test has set
// Reached. The worker people run has no way to set it, see cmd/worker.
func (s *Service) At(b Boundary, operationKey string) {
	if s.Reached != nil {
		s.Reached(b, operationKey)
	}
}
