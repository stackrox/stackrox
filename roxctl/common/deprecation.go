package common

// DeprecatedCommandNotice is a generic deprecation message for CLI commands.
const DeprecatedCommandNotice = "This command is deprecated and will be removed in a future release."

// DeprecatedInFavorOfOperator is a deprecation message for commands superseded by the operator.
const DeprecatedInFavorOfOperator = "This command is deprecated and will be removed in a future release. " +
	"Use the StackRox operator for deployment management instead."

// DeprecatedInitBundlesNotice is the deprecation message for all init-bundle related commands.
// Cobra prints it prefixed with `Command "<name>" is deprecated, `, hence the sentence continuation.
const DeprecatedInitBundlesNotice = "as are all init bundle commands. They will be removed in a future release.\n" +
	"Use Cluster Registration Secrets (CRS) instead to register secured clusters:\n" +
	"\n" +
	"  roxctl central crs generate <name> --output <file>\n" +
	"\n" +
	"See 'roxctl central crs --help' for details."
