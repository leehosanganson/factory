package restjobs

import (
	"context"
	"database/sql"
	"go/version"
	"regexp"
)

type CheckSetup struct {
	Program     string `json:"program"`
	Environment string `json:"environment"`
	Installed   string `json:"installed,omitempty"`
	Minimum     string `json:"minimum,omitempty"`
	Mixed       bool   `json:"mixed,omitempty"`
	WorkerID    string `json:"worker_id,omitempty"`
	WorkerName  string `json:"worker_name,omitempty"`
}

var checkGoVersion = regexp.MustCompile(`^1\.[0-9]{1,4}(\.[0-9]{1,4})?$`)

func (setup CheckSetup) valid(passed bool) bool {
	if setup.WorkerID != "" || setup.WorkerName != "" || setup.Environment != "host" && setup.Environment != "sandbox" || passed && setup.Mixed {
		return false
	}
	switch setup.Program {
	case "cmp", "make", "npm", "node", "python3", "cargo", "dotnet", "git":
		return setup.Installed == "" && setup.Minimum == ""
	case "go":
		if setup.Installed == "" {
			return setup.Minimum == ""
		}
		if !checkGoVersion.MatchString(setup.Installed) || !version.IsValid("go"+setup.Installed) {
			return false
		}
		if passed {
			return setup.Minimum == ""
		}
		return checkGoVersion.MatchString(setup.Minimum) && version.Compare("go"+setup.Installed, "go"+setup.Minimum) < 0
	}
	return false
}

func (check VerificationCheck) validSetup() bool {
	if check.Setup != nil && (check.Outcome != VerificationFailed && check.Outcome != VerificationNotCompleted || check.Detail == VerificationSkippedDetail || !check.Setup.valid(false)) {
		return false
	}
	if check.Confirmed != nil {
		if check.Outcome != VerificationPassed || len(*check.Confirmed) > 9 {
			return false
		}
		for _, program := range *check.Confirmed {
			if !program.valid(true) {
				return false
			}
		}
	}
	return true
}

func recordProjectChecks(ctx context.Context, tx *sql.Tx, worker string, checks []VerificationCheck) error {
	for _, check := range checks {
		if setup := check.Setup; setup != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO factory_project_check_problems AS current_problem(worker_id,environment,program,installed,minimum)
    VALUES ($1,$2,$3,$4,$5) ON CONFLICT(worker_id,environment,program) DO UPDATE SET installed=excluded.installed,
    minimum=CASE WHEN string_to_array(current_problem.minimum,'.')::int[] > string_to_array(excluded.minimum,'.')::int[]
        THEN current_problem.minimum ELSE excluded.minimum END`, worker, setup.Environment, setup.Program, setup.Installed, setup.Minimum); err != nil {
				return err
			}
		}
		if check.Confirmed == nil {
			continue
		}
		for _, program := range *check.Confirmed {
			if _, err := tx.ExecContext(ctx, `MERGE INTO factory_project_check_problems AS problem
    USING (SELECT $4::text AS installed) AS confirmed
    ON problem.worker_id=$1 AND problem.environment=$2 AND problem.program=$3
    WHEN MATCHED AND (problem.minimum='' OR string_to_array(problem.minimum,'.')::int[] <= string_to_array(confirmed.installed,'.')::int[]) THEN DELETE
    WHEN MATCHED AND problem.installed='' AND confirmed.installed<>'' THEN UPDATE SET installed=confirmed.installed`, worker, program.Environment, program.Program, program.Installed); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *PostgresStore) ForgetProjectChecks(ctx context.Context, worker string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM factory_project_check_problems WHERE worker_id=$1`, worker)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

func (s *PostgresStore) ProjectCheckProblems(ctx context.Context) (map[string][]CheckSetup, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT worker_id,environment,program,installed,minimum FROM factory_project_check_problems ORDER BY worker_id,environment,program`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	problems := map[string][]CheckSetup{}
	for rows.Next() {
		var worker string
		var problem CheckSetup
		if err := rows.Scan(&worker, &problem.Environment, &problem.Program, &problem.Installed, &problem.Minimum); err != nil {
			return nil, err
		}
		if problem.Installed == "" {
			problem.Minimum = ""
		}
		problems[worker] = append(problems[worker], problem)
	}
	return problems, rows.Err()
}
