package db

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// PersonalTodoFields is the stored personal checklist membership and details.
type PersonalTodoFields struct {
	Section   string
	Checklist json.RawMessage
	Handoffs  json.RawMessage
}

// PersonalTodoFieldsEdit holds the supplied checklist fields. Nil leaves a field unchanged.
type PersonalTodoFieldsEdit struct {
	Section   *string
	Checklist json.RawMessage
}

// CreatePersonalTodo commits the to-do and its personal checklist details together.
func (d *DB) CreatePersonalTodo(ctx context.Context, t TodoRow, edit PersonalTodoFieldsEdit) error {
	return d.Transaction(ctx, func(tx pgx.Tx) error {
		if err := CreateTodoTx(ctx, tx, t); err != nil {
			return err
		}
		return upsertPersonalTodoFieldsTx(ctx, tx, t.ID, edit)
	})
}

// upsertPersonalTodoFieldsTx saves the supplied details, creating membership for an eligible legacy to-do.
func upsertPersonalTodoFieldsTx(ctx context.Context, tx pgx.Tx, id string, edit PersonalTodoFieldsEdit) error {
	_, err := tx.Exec(ctx, `INSERT INTO pt_items (todo_id, section, checklist)
		VALUES ($1, COALESCE($2, ''), COALESCE($3, '[]'::jsonb))
		ON CONFLICT (todo_id) DO UPDATE SET section = COALESCE($2, pt_items.section),
			checklist = COALESCE($3, pt_items.checklist)`, id, edit.Section, edit.Checklist)
	return err
}

// PersonalTodoDetails reads membership and details in a batch. Eligible legacy to-dos may have no details row yet.
func (d *DB) PersonalTodoDetails(ctx context.Context, ids []string) (map[string]PersonalTodoFields, error) {
	rows, err := d.pool.Query(ctx, `SELECT todo_id, section, checklist, handoffs FROM pt_items WHERE todo_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]PersonalTodoFields)
	for rows.Next() {
		var id string
		var fields PersonalTodoFields
		if err := rows.Scan(&id, &fields.Section, &fields.Checklist, &fields.Handoffs); err != nil {
			return nil, err
		}
		out[id] = fields
	}
	return out, rows.Err()
}

// PersonalTodoLinkKind identifies a task's reference to a personal checklist item.
const PersonalTodoLinkKind = "personal_todo"

// PersonalTodoTaskIDs returns the task IDs linked to each requested personal to-do, ordered by task ID.
func (d *DB) PersonalTodoTaskIDs(ctx context.Context, ids []string) (map[string][]string, error) {
	rows, err := d.pool.Query(ctx, `SELECT external_ref, task_id FROM task_links
		WHERE kind = $1 AND external_ref = ANY($2) ORDER BY external_ref, task_id`, PersonalTodoLinkKind, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]string)
	for rows.Next() {
		var todo, task string
		if err := rows.Scan(&todo, &task); err != nil {
			return nil, err
		}
		out[todo] = append(out[todo], task)
	}
	return out, rows.Err()
}

// PersonalTodoHandoff is a hand-off destination and its recording time, which is nil until delivery is recorded.
type PersonalTodoHandoff struct {
	MachineID string     `json:"machine_id"`
	SessionID string     `json:"session_id"`
	Kind      string     `json:"kind"`
	Title     string     `json:"title,omitempty"`
	At        *time.Time `json:"at"`
}

const readPersonalTodoHandoff = `SELECT machine_id, session_id, kind, title, recorded_at
	FROM pt_handoff_receipts WHERE todo_id = $1 AND op = $2`

func scanPersonalTodoHandoff(row pgx.Row) (*PersonalTodoHandoff, error) {
	var h PersonalTodoHandoff
	err := row.Scan(&h.MachineID, &h.SessionID, &h.Kind, &h.Title, &h.At)
	if err != nil {
		return nil, err
	}
	return &h, nil
}

// PersonalTodoHandoffReceipt reads the destination and receipt for one operation, or nil if it has never been used.
func (d *DB) PersonalTodoHandoffReceipt(ctx context.Context, id, op string) (*PersonalTodoHandoff, error) {
	h, err := scanPersonalTodoHandoff(d.pool.QueryRow(ctx, readPersonalTodoHandoff, id, op))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return h, err
}

// ReservePersonalTodoHandoff binds the operation to its first destination. The caller can retry delivery there.
func (d *DB) ReservePersonalTodoHandoff(ctx context.Context, id, op string, to PersonalTodoHandoff) (h *PersonalTodoHandoff, err error) {
	err = d.Transaction(ctx, func(tx pgx.Tx) error {
		if _, err := LockTodoTx(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pt_handoff_receipts (todo_id, op, machine_id, session_id, kind, title)
			VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (todo_id, op) DO NOTHING`,
			id, op, to.MachineID, to.SessionID, to.Kind, to.Title); err != nil {
			return err
		}
		h, err = scanPersonalTodoHandoff(tx.QueryRow(ctx, readPersonalTodoHandoff, id, op))
		return err
	})
	return h, err
}

// RecordPersonalTodoHandoff commits a successful receipt and appends to the bounded display history only once.
func (d *DB) RecordPersonalTodoHandoff(ctx context.Context, id, op string, at time.Time, limit int) (recorded bool, err error) {
	err = d.Transaction(ctx, func(tx pgx.Tx) error {
		if _, err := LockTodoTx(ctx, tx, id); err != nil {
			return err
		}
		to, err := scanPersonalTodoHandoff(tx.QueryRow(ctx, `UPDATE pt_handoff_receipts SET recorded_at = $3
			WHERE todo_id = $1 AND op = $2 AND recorded_at IS NULL
			RETURNING machine_id, session_id, kind, title, recorded_at`, id, op, at))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // an overlapping request has already recorded the hand-off
		}
		if err != nil {
			return err
		}
		to.At = &at
		_, err = tx.Exec(ctx, `INSERT INTO pt_items (todo_id, handoffs) VALUES ($1, $2)
			ON CONFLICT (todo_id) DO UPDATE SET handoffs =
				(CASE WHEN jsonb_array_length(pt_items.handoffs) >= $3 THEN pt_items.handoffs - 0
				 ELSE pt_items.handoffs END) || EXCLUDED.handoffs`,
			id, []PersonalTodoHandoff{*to}, limit)
		recorded = err == nil
		return err
	})
	return recorded && err == nil, err
}
