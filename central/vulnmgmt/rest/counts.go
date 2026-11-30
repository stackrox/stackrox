package rest

import (
	"net/http"
)

// CountResponse holds a single entity count.
type CountResponse struct {
	Count int `json:"count"`
}

// getCVECount returns the number of distinct CVEs matching the query.
//
// The caller is expected to scope the query to a single severity (or another
// selective filter). This is intentionally one count per request: a single
// aggregate with the severity predicate can use the
// imagecvesv2_severity_state_isfixable_imageidv2 index, while a query that
// computes all severities at once has to scan the entire observed set.
func (h *handler) getCVECount(w http.ResponseWriter, r *http.Request) {
	query, err := parseSearchQuery(r)
	if err != nil {
		writeError(w, err, http.StatusBadRequest)
		return
	}

	count, err := h.deps.CVECountView.Count(r.Context(), queryWithoutTraversal(query))
	if err != nil {
		writeError(w, err, http.StatusInternalServerError)
		return
	}

	writeJSON(w, CountResponse{Count: count})
}

// getImageCount returns the number of images matching the query.
func (h *handler) getImageCount(w http.ResponseWriter, r *http.Request) {
	query, err := parseSearchQuery(r)
	if err != nil {
		writeError(w, err, http.StatusBadRequest)
		return
	}

	count, err := h.deps.ImageStore.Count(r.Context(), queryWithoutTraversal(query))
	if err != nil {
		writeError(w, err, http.StatusInternalServerError)
		return
	}

	writeJSON(w, CountResponse{Count: count})
}

// getDeploymentCount returns the number of deployments matching the query.
func (h *handler) getDeploymentCount(w http.ResponseWriter, r *http.Request) {
	query, err := parseSearchQuery(r)
	if err != nil {
		writeError(w, err, http.StatusBadRequest)
		return
	}

	count, err := h.deps.DeploymentStore.Count(r.Context(), queryWithoutTraversal(query))
	if err != nil {
		writeError(w, err, http.StatusInternalServerError)
		return
	}

	writeJSON(w, CountResponse{Count: count})
}
