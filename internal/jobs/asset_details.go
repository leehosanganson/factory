package restjobs

import (
	"context"
	"slices"
)

// AssetDetails contains just enough to check access and label a link. For a ticket
// this includes the repository of every run, not only the one in the title.
type AssetDetails struct {
	AssetRef
	Ticket   *ThreadSnapshot
	Schedule *Schedule
}

func (m *LocalManager) AssetsByNumber(_ context.Context, numbers []int64) (map[int64]AssetDetails, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	found := make(map[int64]AssetDetails)
	for _, number := range numbers {
		if number < 1 || number > int64(len(m.assetRefs)) || hiddenPage(m.assetRefs[number-1]) {
			continue
		}
		item := AssetDetails{AssetRef: m.assetRefs[number-1]}
		if item.Kind == AssetTicket {
			if thread := m.threads[item.Ref]; thread != nil {
				snapshot := m.threadSnapshotLocked(thread)
				item.Ticket = &snapshot
			}
		}
		found[number] = item
	}
	return found, nil
}

func (s sqlAssetIDs) AssetsByNumber(ctx context.Context, numbers []int64) (map[int64]AssetDetails, error) {
	found := make(map[int64]AssetDetails)
	for batch := range slices.Chunk(numbers, assetBatch) {
		if err := s.readAssetDetails(ctx, batch, found); err != nil {
			return nil, errAssetNumbers
		}
	}
	return found, nil
}

func (s sqlAssetIDs) readAssetDetails(ctx context.Context, numbers []int64, found map[int64]AssetDetails) error {
	args := make([]any, len(numbers))
	for i, n := range numbers {
		args[i] = n
	}
	request := "j.request_json"
	asked := "(e.evidence_json->>'awaiting_answer') IS NOT NULL"
	if s.postgres {
		request += "::jsonb"
		asked = "(e.evidence_json::jsonb->>'awaiting_answer') IS NOT NULL AND " + taskQuestionSQL + " IS NOT FALSE"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.number,a.kind,a.ref,COALESCE(t.id,''),COALESCE(t.submitter,''),COALESCE(t.owner,''),
 COALESCE(t.task,''),COALESCE(t.repository,''),COALESCE(j.id,''),COALESCE(j.status,''),
 COALESCE(`+request+`->>'repository',''),COALESCE(`+request+`->>'task',''),`+asked+`,
 COALESCE(s.id,''),COALESCE(s.owner,''),COALESCE(s.repository,''),COALESCE(s.task,''),COALESCE(`+personalStepSQL(s.postgres)+`,false),COALESCE(m.line,'')
 FROM factory_asset_ids a
 LEFT JOIN factory_threads t ON a.kind='ticket' AND t.id=a.ref
 LEFT JOIN factory_thread_jobs m ON m.thread_id=t.id
 LEFT JOIN factory_jobs j ON j.id=m.job_id
 LEFT JOIN factory_job_verification_evidence e ON e.job_id=j.id
 LEFT JOIN factory_schedules s ON a.kind='schedule' AND s.id=a.ref
 WHERE NOT (a.kind='page' AND a.ref LIKE '/%') AND (a.kind<>'file' OR EXISTS (SELECT 1 FROM factory_returned_files f WHERE f.project||'/'||f.name=a.ref AND f.deleted=0 AND f.media<>'')) AND a.number IN `+assetParams(0, len(args))+` ORDER BY a.number,m.position`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var number int64
		var ref AssetRef
		var t Thread
		var j Snapshot
		var schedule Schedule
		var awaiting, personal bool
		if err := rows.Scan(&number, &ref.Kind, &ref.Ref, &t.ID, &t.Submitter, &t.Owner, &t.Task, &t.Repository, &j.ID, &j.Status, &j.Request.Repository, &j.Request.Task, &awaiting, &schedule.ID, &schedule.Owner, &schedule.Repository, &schedule.Task, &personal, &j.Line); err != nil {
			return err
		}
		item := found[number]
		item.AssetRef = ref
		if t.ID != "" && item.Ticket == nil {
			if personal {
				t.Status = ThreadStatusTodo
			}
			item.Ticket = &ThreadSnapshot{Thread: t}
		}
		if j.ID != "" {
			if awaiting {
				j.Verification = &VerificationEvidence{AwaitingAnswer: &AwaitingAnswer{}}
			}
			item.Ticket.Jobs = append(item.Ticket.Jobs, j)
		}
		if schedule.ID != "" {
			item.Schedule = &schedule
		}
		found[number] = item
	}
	for _, number := range numbers {
		if ticket := found[number].Ticket; ticket != nil && ticket.Thread.Status == "" {
			ticket.settle(nil)
		}
	}
	return rows.Err()
}
