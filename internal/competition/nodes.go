package competition

// OfficialNode keeps the source values used to compare catalog revisions,
// including times that would otherwise be lost in the API's date-only field.
type OfficialNode struct {
	ID              string
	Kind            string
	Label           string
	OpensAt         string
	ClosesAt        string
	SourceID        string
	SourceURL       string
	Verification    string
	TrackID         string
	RegistrationURL string
}

func (e Edition) OfficialNodes() []OfficialNode {
	sources := make(map[string]string, len(e.Sources))
	for _, source := range e.Sources {
		sources[source.ID] = source.URL
	}
	nodes := make([]OfficialNode, 0, len(e.Windows))
	for _, window := range e.Windows {
		kind := window.Kind
		if kind == "" && window.Entry {
			kind = "submission"
			if window.Scope == "campus" && e.Level != "campus" {
				kind = "internal_registration"
			}
		}
		if kind == "" {
			continue
		}
		nodes = append(nodes, OfficialNode{
			ID: window.ID, Kind: kind, Label: window.Stage,
			OpensAt: window.OpensAt, ClosesAt: window.ClosesAt,
			SourceID: window.SourceID, SourceURL: sources[window.SourceID],
			Verification: window.Verification, TrackID: window.TrackID, RegistrationURL: window.RegistrationURL,
		})
	}
	return nodes
}
