package admin

import (
	"fmt"

	"github.com/enebula/charge/internal/stations"
)

// subjectInScope returns an SQL predicate saying that the subject held by
// expr (a text such as "station:<id>", the form of audit_logs.target and of
// an alert's subject_id) belongs to the scope, appending its argument to
// args. The whole network sees every subject; an organization sees its own
// organization, stations, chargers, connectors and sessions, and nothing else
// (payments, users, tariffs and the system are network matters); the zero
// scope sees nothing.
func subjectInScope(sc stations.Scope, expr string, args *[]any) string {
	if sc.All() {
		return "TRUE"
	}
	org, ok := sc.Org()
	if !ok {
		return "FALSE"
	}
	*args = append(*args, org)
	n := len(*args)
	kind := fmt.Sprintf("split_part(%s, ':', 1)", expr)
	id := fmt.Sprintf("split_part(%s, ':', 2)", expr)
	return fmt.Sprintf(`(CASE %[1]s
		WHEN 'organization' THEN %[2]s = ($%[3]d::uuid)::text
		WHEN 'station' THEN EXISTS (SELECT 1 FROM stations x WHERE x.id::text = %[2]s AND x.organization_id = $%[3]d)
		WHEN 'charger' THEN EXISTS (SELECT 1 FROM chargers x JOIN stations y ON y.id = x.station_id
			WHERE x.id::text = %[2]s AND y.organization_id = $%[3]d)
		WHEN 'connector' THEN EXISTS (SELECT 1 FROM connectors x JOIN chargers y ON y.id = x.charger_id
			JOIN stations z ON z.id = y.station_id WHERE x.id::text = %[2]s AND z.organization_id = $%[3]d)
		WHEN 'session' THEN EXISTS (SELECT 1 FROM charging_sessions x JOIN connectors y ON y.id = x.connector_id
			JOIN chargers z ON z.id = y.charger_id JOIN stations w ON w.id = z.station_id
			WHERE x.id::text = %[2]s AND w.organization_id = $%[3]d)
		ELSE FALSE END)`, kind, id, n)
}

// customerInScope returns an SQL predicate saying that the customer whose id
// is userCol may be seen in the scope: everyone for the whole network; for an
// organization, those who have charged (any session) at its stations.
func customerInScope(sc stations.Scope, userCol string, args *[]any) string {
	if sc.All() {
		return "TRUE"
	}
	pred := sc.Predicate("ss.organization_id", args)
	return fmt.Sprintf(`EXISTS (SELECT 1 FROM charging_sessions cx JOIN connectors cnx ON cnx.id = cx.connector_id
		JOIN chargers chx ON chx.id = cnx.charger_id JOIN stations ss ON ss.id = chx.station_id
		WHERE cx.user_id = %s AND %s)`, userCol, pred)
}
