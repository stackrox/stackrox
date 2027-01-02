package postgres

//go:generate pg-table-bindings-wrapper --type=storage.ComplianceOperatorSuiteV2 --references storage.Cluster --search-category COMPLIANCE_SUITES
