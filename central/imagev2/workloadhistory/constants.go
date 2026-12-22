package workloadhistory

// HistoricalWorkloadsPerImage is the number of historical workloads kept per inactive image.
//
// The feature request mentions the last known workload context. As a consequence
// the choice is to use a constant here. Should the need for a configurable workload context size
// arise, this constant could be replaced by an environment variable.
const HistoricalWorkloadsPerImage = 1
