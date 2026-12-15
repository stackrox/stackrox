package postgres

import (
	"context"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
)

const disposableMatcherDBEnv = "SCANNER_CI_DISPOSABLE_DB"

// This order converts referencing tables before the tables they reference.
var matcherTables = []string{
	"last_vuln_update",
	"uo_enrich",
	"uo_vuln",
	"updater_status",
	"vulnerability_alias",
	"vulnerability_self",
	"alias",
	"enrichment",
	"update_operation",
	"vuln",
	"alias_namespace",
}

const makeMatcherTablesUnloggedSQL = `DO $matcher$
DECLARE
	table_name text;
	table_kind "char";
	persistence "char";
	populated boolean;
	all_unlogged boolean := true;
	table_names text[] := ARRAY[
		'last_vuln_update', 'uo_enrich', 'uo_vuln', 'updater_status',
		'vulnerability_alias', 'vulnerability_self', 'alias', 'enrichment',
		'update_operation', 'vuln', 'alias_namespace'
	];
	table_schema text := current_schema();
BEGIN
	IF current_setting('fsync') <> 'off' OR current_setting('synchronous_commit') <> 'off' THEN
		RAISE EXCEPTION 'SCANNER_CI_DISPOSABLE_DB requires fsync=off and synchronous_commit=off';
	END IF;
	IF table_schema IS NULL THEN
		RAISE EXCEPTION 'no current schema for matcher tables';
	END IF;

	FOREACH table_name IN ARRAY table_names LOOP
		SELECT c.relkind, c.relpersistence INTO table_kind, persistence
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = table_schema AND c.relname = table_name;
		IF NOT FOUND OR table_kind <> 'r' THEN
			RAISE EXCEPTION 'matcher table % is missing; refusing disposable database setup', table_name;
		END IF;
		all_unlogged := all_unlogged AND persistence = 'u';
	END LOOP;
	IF all_unlogged THEN
		RETURN;
	END IF;

	FOREACH table_name IN ARRAY table_names LOOP
		EXECUTE format('LOCK TABLE %I.%I IN ACCESS EXCLUSIVE MODE', table_schema, table_name);
	END LOOP;

	all_unlogged := true;
	FOREACH table_name IN ARRAY table_names LOOP
		SELECT c.relpersistence INTO persistence
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = table_schema AND c.relname = table_name;
		all_unlogged := all_unlogged AND persistence = 'u';
	END LOOP;
	IF all_unlogged THEN
		RETURN;
	END IF;

	FOREACH table_name IN ARRAY table_names LOOP
		EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I.%I LIMIT 1)', table_schema, table_name) INTO populated;
		IF populated THEN
			RAISE EXCEPTION 'refusing to make populated matcher table % unlogged', table_name;
		END IF;
	END LOOP;

	FOREACH table_name IN ARRAY table_names LOOP
		SELECT c.relpersistence INTO persistence
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = table_schema AND c.relname = table_name;
		IF persistence <> 'u' THEN
			EXECUTE format('ALTER TABLE %I.%I SET UNLOGGED', table_schema, table_name);
		END IF;
	END LOOP;
END
$matcher$;`

func enableDisposableMatcherTables(ctx context.Context, pool *pgxpool.Pool) error {
	if os.Getenv(disposableMatcherDBEnv) != "true" {
		return nil
	}
	if pool == nil {
		return fmt.Errorf("%s is true but matcher database pool is nil", disposableMatcherDBEnv)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin disposable matcher table setup: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, makeMatcherTablesUnloggedSQL); err != nil {
		return fmt.Errorf("configure disposable matcher tables: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit disposable matcher table setup: %w", err)
	}
	return nil
}
