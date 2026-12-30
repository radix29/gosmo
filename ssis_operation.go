package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ssis_operation.go covers the catalog's operations: what it has done and is
// doing — deployments, validations and executions — with their messages, and
// stopping one.

// SSISStatus is the state of an operation, in the catalog's codes.
type SSISStatus int

const (
	SSISStatusCreated           SSISStatus = 1
	SSISStatusRunning           SSISStatus = 2
	SSISStatusCanceled          SSISStatus = 3
	SSISStatusFailed            SSISStatus = 4
	SSISStatusPending           SSISStatus = 5
	SSISStatusEndedUnexpectedly SSISStatus = 6
	SSISStatusSucceeded         SSISStatus = 7
	SSISStatusStopping          SSISStatus = 8
	SSISStatusCompleted         SSISStatus = 9
)

func (s SSISStatus) String() string {
	switch s {
	case SSISStatusCreated:
		return "Created"
	case SSISStatusRunning:
		return "Running"
	case SSISStatusCanceled:
		return "Canceled"
	case SSISStatusFailed:
		return "Failed"
	case SSISStatusPending:
		return "Pending"
	case SSISStatusEndedUnexpectedly:
		return "Ended Unexpectedly"
	case SSISStatusSucceeded:
		return "Succeeded"
	case SSISStatusStopping:
		return "Stopping"
	case SSISStatusCompleted:
		return "Completed"
	}
	return fmt.Sprintf("SSISStatus(%d)", int(s))
}

// Active reports an operation that has started and not finished.
func (s SSISStatus) Active() bool {
	return s == SSISStatusRunning || s == SSISStatusPending || s == SSISStatusStopping
}

// Finished reports an operation whose state will not change again.
func (s SSISStatus) Finished() bool { return s != SSISStatusCreated && !s.Active() }

// SSISOperationType is what an operation does, in the catalog's codes.
type SSISOperationType int

const (
	SSISOpInitialize       SSISOperationType = 1
	SSISOpCleanRetention   SSISOperationType = 2
	SSISOpCleanVersions    SSISOperationType = 3
	SSISOpDeployProject    SSISOperationType = 101
	SSISOpDeployPackages   SSISOperationType = 102
	SSISOpRestoreProject   SSISOperationType = 106
	SSISOpExecute          SSISOperationType = 200
	SSISOpStop             SSISOperationType = 202
	SSISOpValidateProject  SSISOperationType = 300
	SSISOpValidatePackage  SSISOperationType = 301
	SSISOpConfigureCatalog SSISOperationType = 1000
)

func (t SSISOperationType) String() string {
	switch t {
	case SSISOpInitialize:
		return "Initialize"
	case SSISOpCleanRetention:
		return "Retention cleanup"
	case SSISOpCleanVersions:
		return "Version cleanup"
	case SSISOpDeployProject:
		return "Deploy project"
	case SSISOpDeployPackages:
		return "Deploy packages"
	case SSISOpRestoreProject:
		return "Restore project"
	case SSISOpExecute:
		return "Execute package"
	case SSISOpStop:
		return "Stop operation"
	case SSISOpValidateProject:
		return "Validate project"
	case SSISOpValidatePackage:
		return "Validate package"
	case SSISOpConfigureCatalog:
		return "Configure catalog"
	}
	return fmt.Sprintf("Operation %d", int(t))
}

// SSISOperation is one operation of the catalog.
type SSISOperation struct {
	server *Server

	OperationID int64
	Type        SSISOperationType
	ObjectName  string
	Status      SSISStatus
	CreatedTime time.Time
	StartTime   time.Time // zero when not started
	EndTime     time.Time // zero when not finished
	Caller      string
	StoppedBy   string
	ProcessID   int
	Machine     string
}

// Server returns the server the operation is on.
func (o *SSISOperation) Server() *Server { return o.server }

// OperationRef returns a handle to an operation without reading it: an
// execution's, a validation's or a deployment's id is an operation's.
func (is IntegrationServices) OperationRef(id int64) *SSISOperation {
	return &SSISOperation{server: is.server, OperationID: id}
}

// SSISOperationFilter chooses operations, executions and validations. Its zero
// value is all of them.
type SSISOperationFilter struct {
	// Since leaves out what was created before it.
	Since time.Time

	Statuses []SSISStatus

	// Types applies to Operations only.
	Types []SSISOperationType

	// Folder, Project and Package apply to Executions and Validations only.
	Folder, Project, Package string

	// Limit is the most rows returned, the newest; 0 is no limit.
	Limit int
}

// where renders the filter over the view's columns. created names the column
// Since compares, and named says whether the view has the folder, project
// and package (packageColumn) ones.
func (f SSISOperationFilter) where(created, packageColumn string) (string, []any) {
	var conds []string
	var b boundArgs
	codes := func(column string, vals []int) {
		if len(vals) > 0 {
			conds = append(conds, column+" IN ("+strings.Trim(strings.ReplaceAll(fmt.Sprint(vals), " ", ", "), "[]")+")")
		}
	}
	if !f.Since.IsZero() {
		b.vals = append(b.vals, f.Since)
		conds = append(conds, fmt.Sprintf("%s >= @p%d", created, len(b.vals)))
	}
	var statuses, types []int
	for _, s := range f.Statuses {
		statuses = append(statuses, int(s))
	}
	for _, t := range f.Types {
		types = append(types, int(t))
	}
	codes("o.status", statuses)
	if packageColumn == "" {
		codes("o.operation_type", types)
	} else {
		for _, c := range [][2]string{{"o.folder_name", f.Folder}, {"o.project_name", f.Project}, {packageColumn, f.Package}} {
			if c[1] != "" {
				conds = append(conds, c[0]+" = "+b.str(c[1]))
			}
		}
	}
	if len(conds) == 0 {
		return "", nil
	}
	return "\nWHERE  " + strings.Join(conds, " AND "), b.vals
}

func (f SSISOperationFilter) top() string {
	if f.Limit > 0 {
		return fmt.Sprintf("TOP (%d) ", f.Limit)
	}
	return ""
}

const ssisOperationColumns = `o.operation_id, o.operation_type, ISNULL(o.object_name, N''), o.status, o.created_time, o.start_time,
       o.end_time, o.caller_name, ISNULL(o.stopped_by_name, N''), ISNULL(o.process_id, 0), ISNULL(o.machine_name, N'')
FROM   catalog.operations o`

func scanSSISOperation(d *Database, scan func(...any) error) (*SSISOperation, error) {
	o := &SSISOperation{server: d.server}
	var start, end sql.NullTime
	err := scan(&o.OperationID, &o.Type, &o.ObjectName, &o.Status, &o.CreatedTime, &start, &end, &o.Caller,
		&o.StoppedBy, &o.ProcessID, &o.Machine)
	o.StartTime, o.EndTime = start.Time, end.Time
	return o, err
}

// Operations lists the catalog's operations, newest first.
func (is IntegrationServices) Operations(ctx context.Context, f SSISOperationFilter) ([]*SSISOperation, error) {
	where, args := f.where("o.created_time", "")
	return readAll(ctx, is.db(), scanSSISOperation, "\nSELECT "+f.top()+ssisOperationColumns+where+"\nORDER  BY o.operation_id DESC",
		args, "list SSIS operations")
}

// OperationByID reads one operation, or returns an error wrapping ErrNotFound.
func (is IntegrationServices) OperationByID(ctx context.Context, id int64) (*SSISOperation, error) {
	return readByName(ctx, is.db(), scanSSISOperation, "\nSELECT "+ssisOperationColumns+"\nWHERE  o.operation_id = @p1", []any{id},
		notFoundf("gosmo: SSIS operation %d not found", id), fmt.Sprintf("read SSIS operation %d", id))
}

// Stop ends an execution or a validation that is Running; the server refuses
// any other status, Pending included (Msg 27124). It marks the operation
// Stopping and returns; it is Canceled once its process has gone.
func (o *SSISOperation) Stop(ctx context.Context) error {
	return o.server.IntegrationServices().exec(ctx, fmt.Sprintf("stop SSIS operation %d", o.OperationID),
		new(ssisCall).raw("@operation_id", fmt.Sprint(o.OperationID)).render("stop_operation"))
}

// SSISMessageType is the kind of an operation's message, in the catalog's
// codes.
type SSISMessageType int

const (
	SSISMessagePreValidate   SSISMessageType = 10
	SSISMessagePostValidate  SSISMessageType = 20
	SSISMessagePreExecute    SSISMessageType = 30
	SSISMessagePostExecute   SSISMessageType = 40
	SSISMessageStatusChange  SSISMessageType = 50
	SSISMessageProgress      SSISMessageType = 60
	SSISMessageInformation   SSISMessageType = 70
	SSISMessageVariable      SSISMessageType = 80
	SSISMessageDiagnostic    SSISMessageType = 90
	SSISMessageQueryCancel   SSISMessageType = 100
	SSISMessageWarning       SSISMessageType = 110
	SSISMessageError         SSISMessageType = 120
	SSISMessageTaskFailed    SSISMessageType = 130
	SSISMessageDiagnosticEx  SSISMessageType = 140
	SSISMessageCustom        SSISMessageType = 200
	SSISMessageNonDiagnostic SSISMessageType = 400
)

func (t SSISMessageType) String() string {
	switch t {
	case SSISMessagePreValidate:
		return "Pre-validate"
	case SSISMessagePostValidate:
		return "Post-validate"
	case SSISMessagePreExecute:
		return "Pre-execute"
	case SSISMessagePostExecute:
		return "Post-execute"
	case SSISMessageStatusChange:
		return "Status change"
	case SSISMessageProgress:
		return "Progress"
	case SSISMessageInformation:
		return "Information"
	case SSISMessageVariable:
		return "Variable change"
	case SSISMessageDiagnostic, SSISMessageDiagnosticEx:
		return "Diagnostic"
	case SSISMessageQueryCancel:
		return "Query cancel"
	case SSISMessageWarning:
		return "Warning"
	case SSISMessageError:
		return "Error"
	case SSISMessageTaskFailed:
		return "Task failed"
	case SSISMessageCustom:
		return "Custom"
	case SSISMessageNonDiagnostic:
		return "Non-diagnostic"
	}
	return fmt.Sprintf("Message type %d", int(t))
}

// SSISMessage is one message of an operation. A message logged by a package
// has the names; one from the catalog itself has only a source.
type SSISMessage struct {
	// ID orders the messages; see MessagesAfter. It is 0 for one from a Scale
	// Out worker, which the catalog gives none.
	ID int64

	Time          time.Time
	Type          SSISMessageType
	Text          string
	Package       string
	Event         string
	Source        string
	ExecutionPath string
}

// Messages lists the operation's messages, oldest first. With types it is
// only those.
func (o *SSISOperation) Messages(ctx context.Context, types ...SSISMessageType) ([]SSISMessage, error) {
	return o.MessagesAfter(ctx, 0, types...)
}

// LatestMessages is Messages for the newest limit of them, still oldest first;
// 0 is no limit. Messages from a Scale Out worker, which have no ID, count as
// the oldest.
func (o *SSISOperation) LatestMessages(ctx context.Context, limit int, types ...SSISMessageType) ([]SSISMessage, error) {
	if limit < 0 {
		return nil, invalidf("gosmo: list messages of SSIS operation %d: the limit is negative", o.OperationID)
	}
	return o.messages(ctx, 0, limit, types)
}

// MessagesAfter is Messages for the ones logged since the message whose ID is
// after, for following a running operation; 0 is all of them. One written at the
// same time as that message, or by a Scale Out worker, can be missing: read
// Messages once the operation has ended.
func (o *SSISOperation) MessagesAfter(ctx context.Context, after int64, types ...SSISMessageType) ([]SSISMessage, error) {
	return o.messages(ctx, after, 0, types)
}

func (o *SSISOperation) messages(ctx context.Context, after int64, limit int, types []SSISMessageType) ([]SSISMessage, error) {
	top, order := "", "m.event_message_id, m.message_time"
	if limit > 0 {
		top, order = fmt.Sprintf("TOP (%d) ", limit), "m.event_message_id DESC, m.message_time DESC"
	}
	q := `
SELECT ` + top + `ISNULL(m.event_message_id, 0), m.message_time, m.message_type, ISNULL(m.message, N''), ISNULL(m.package_name, N''), ISNULL(m.event_name, N''),
       ISNULL(m.message_source_name, N''), ISNULL(m.execution_path, N'')
FROM   catalog.event_messages m
WHERE  m.operation_id = @p1`
	args := []any{o.OperationID}
	if after > 0 {
		q += " AND m.event_message_id > @p2"
		args = append(args, after)
	}
	if len(types) > 0 {
		var codes []string
		for _, t := range types {
			codes = append(codes, fmt.Sprint(int(t)))
		}
		q += " AND m.message_type IN (" + strings.Join(codes, ", ") + ")"
	}
	rows, err := o.server.IntegrationServices().db().query(ctx, q+"\nORDER  BY "+order, args...)
	ms, err := scanRows(rows, err, fmt.Sprintf("list messages of SSIS operation %d", o.OperationID), func(scan func(...any) error) (SSISMessage, error) {
		var m SSISMessage
		return m, scan(&m.ID, &m.Time, &m.Type, &m.Text, &m.Package, &m.Event, &m.Source, &m.ExecutionPath)
	})
	if limit > 0 {
		slices.Reverse(ms)
	}
	return ms, err
}
