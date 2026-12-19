package env

var (
	// ProcessAddBatchSize defines the number of process indicators to write in a single batch
	ProcessAddBatchSize = RegisterIntegerSetting("ROX_CENTRAL_ADD_PROCESS_BATCH_SIZE", 5000)

	// ProcessArgumentSecretDisabledPatterns lists built-in process-argument secret
	// pattern ids to skip, separated by commas. Ids are flags, connection-uri,
	// authorization-header, api-key-header, query, and user-flag.
	ProcessArgumentSecretDisabledPatterns = RegisterSetting("ROX_PROCESS_ARGUMENT_SECRET_DISABLED_PATTERNS")

	// ProcessArgumentSecretExtraRegexes adds administrator-defined redaction
	// patterns. Separate expressions with ";;". When an expression has a
	// capturing group, the first group is redacted; otherwise the full match
	// is redacted. Example: -p(\S+) redacts a MySQL-style attached password.
	ProcessArgumentSecretExtraRegexes = RegisterSetting("ROX_PROCESS_ARGUMENT_SECRET_EXTRA_REGEXES")
)
