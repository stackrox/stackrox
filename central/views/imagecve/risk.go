package imagecve

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	imagev2common "github.com/stackrox/rox/central/imagev2/common"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/contextutil"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgutils"
	"github.com/stackrox/rox/pkg/search"
	pgSearch "github.com/stackrox/rox/pkg/search/postgres"
)

// Risk summarizes scan metadata across the images a caller may read.
type Risk struct {
	maxEPSS         *float64
	knownExploit    bool
	knownRansomware bool
}

func (r *Risk) EPSSProbability() *float64        { return r.maxEPSS }
func (r *Risk) HasKnownExploit() bool            { return r.knownExploit }
func (r *Risk) HasKnownRansomwareCampaign() bool { return r.knownRansomware }

// Include retains a recorded zero EPSS and evaluates exploit data independently of EPSS.
func (r *Risk) Include(info *storage.CVEInfo) {
	if epss := info.GetEpss(); epss != nil {
		r.includeEPSS(epss.GetEpssProbability())
	}
	exploit := info.GetExploit()
	r.knownExploit = r.knownExploit || exploit != nil
	r.knownRansomware = r.knownRansomware || exploit.GetKnownRansomwareCampaignUse() == "Known"
}

func (r *Risk) includeEPSS(score float32) {
	p := float64(score)
	if r.maxEPSS == nil || p > *r.maxEPSS {
		r.maxEPSS = &p
	}
}

// GetRisk summarizes a page of CVEs across readable images, regardless of the inventory filter.
func (v *imageCVECoreViewImpl) GetRisk(ctx context.Context, cves []string) (map[string]*Risk, error) {
	if len(cves) == 0 {
		return nil, nil
	}
	ctx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, queryTimeout)
	defer cancel()
	q := imagev2common.WithRowsFromImageV2Only(search.NewQueryBuilder().AddExactMatches(search.CVE, cves...).ProtoQuery())
	visible, args, err := pgSearch.CompileScopedRows(ctx, v.schema, q)
	if err != nil || visible == "" {
		return nil, err
	}
	// Older rows can lack projected fields. The stored EPSS column also uses zero for
	// both a missing score and a recorded 0%. Decode those rows in the same snapshot.
	statement := `WITH occurrences AS NOT MATERIALIZED (
	    SELECT v.*, (COALESCE(v.cvebaseinfo_epss_epssprobability, 0) > 0
	        AND v.cvebaseinfo_cisakev IS NOT NULL
	        AND v.cvebaseinfo_knownransomwarecampaign IS NOT NULL) AS projected
	    FROM (` + visible + `) v
	)
	SELECT cvebaseinfo_cve, MAX(cvebaseinfo_epss_epssprobability)::real,
	       BOOL_OR(cvebaseinfo_cisakev), BOOL_OR(cvebaseinfo_knownransomwarecampaign), NULL::bytea
	FROM occurrences WHERE projected GROUP BY cvebaseinfo_cve
	UNION ALL
	SELECT cvebaseinfo_cve, 0::real, false, false, serialized FROM occurrences WHERE NOT projected`
	var db postgres.Queryable = v.db
	if tx, ok := postgres.TxFromContext(ctx); ok {
		db = tx
	}
	return pgutils.Retry2(ctx, func() (map[string]*Risk, error) {
		start := time.Now()
		rows, err := db.Query(ctx, statement, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		event := postgres.AddTracedQuery(ctx, start, statement, args...)
		result := make(map[string]*Risk, len(cves))
		var cve string
		var score float32
		var exploit, ransomware bool
		var serialized []byte
		tag, err := pgx.ForEachRow(rows, []any{&cve, &score, &exploit, &ransomware, &serialized}, func() error {
			risk := result[cve]
			if risk == nil {
				risk = new(Risk)
				result[cve] = risk
			}
			if serialized != nil {
				var vuln storage.ImageCVEV2
				if err := vuln.UnmarshalVTUnsafe(serialized); err != nil {
					return err
				}
				risk.Include(vuln.GetCveBaseInfo())
			} else {
				risk.includeEPSS(score)
				risk.knownExploit = risk.knownExploit || exploit
				risk.knownRansomware = risk.knownRansomware || ransomware
			}
			return nil
		})
		event.SetRowsAccessed(int(tag.RowsAffected()))
		return result, err
	})
}
