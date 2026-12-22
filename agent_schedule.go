package gosmo

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ============================================================
// SQL Server Agent -- Schedules
// ============================================================

// ScheduleFreqType mirrors sysschedules.freq_type.
type ScheduleFreqType int

const (
	FreqOnce            ScheduleFreqType = 1
	FreqDaily           ScheduleFreqType = 4
	FreqWeekly          ScheduleFreqType = 8
	FreqMonthly         ScheduleFreqType = 16
	FreqMonthlyRelative ScheduleFreqType = 32
	FreqAutoStart       ScheduleFreqType = 64
	FreqOnIdle          ScheduleFreqType = 128
)

// ScheduleSubdayType mirrors sysschedules.freq_subday_type.
type ScheduleSubdayType int

const (
	SubdayOnce    ScheduleSubdayType = 1
	SubdaySeconds ScheduleSubdayType = 2
	SubdayMinutes ScheduleSubdayType = 4
	SubdayHours   ScheduleSubdayType = 8
)

// Weekday bitmask values for a FreqWeekly schedule's FreqInterval.
const (
	WeekdaySunday    = 1
	WeekdayMonday    = 2
	WeekdayTuesday   = 4
	WeekdayWednesday = 8
	WeekdayThursday  = 16
	WeekdayFriday    = 32
	WeekdaySaturday  = 64
)

// Single-value day codes for a FreqMonthlyRelative schedule's FreqInterval.
// Unlike FreqWeekly's bitmask above, these are sequential (1=Sunday through
// 7=Saturday), not powers of two, plus three special values.
const (
	RelativeDaySunday     = 1
	RelativeDayMonday     = 2
	RelativeDayTuesday    = 3
	RelativeDayWednesday  = 4
	RelativeDayThursday   = 5
	RelativeDayFriday     = 6
	RelativeDaySaturday   = 7
	RelativeDayDay        = 8
	RelativeDayWeekday    = 9
	RelativeDayWeekendDay = 10
)

// FreqRelativeInterval values for a FreqMonthlyRelative schedule.
const (
	RelativeFirst  = 1
	RelativeSecond = 2
	RelativeThird  = 4
	RelativeFourth = 8
	RelativeLast   = 16
)

// noEndDateYYYYMMDD is the sysschedules.active_end_date sentinel SQL Server
// Agent uses to mean "no end date".
const noEndDateYYYYMMDD = 99991231

// Schedule represents a shared SQL Server Agent schedule
// (msdb.dbo.sysschedules), which may be attached to more than one job.
type Schedule struct {
	server *Server
	ID     int
	// UID is the schedule_uid, by which a policy refers to its schedule
	// (Policy.ScheduleUID).
	UID                  string
	Name                 string
	Enabled              bool
	FreqType             ScheduleFreqType
	FreqInterval         int
	FreqSubdayType       ScheduleSubdayType
	FreqSubdayInterval   int
	FreqRelativeInterval int
	FreqRecurrenceFactor int
	ActiveStartDate      time.Time
	// ActiveEndDate is the zero Time when the schedule has no end date.
	ActiveEndDate time.Time
	// ActiveStartTime and ActiveEndTime are HHMMSS integers, e.g. 10000 = 01:00:00.
	ActiveStartTime int
	ActiveEndTime   int
	OwnerLoginName  string
	CreateDate      time.Time
	ModifyDate      time.Time
}

// Server returns the server the schedule belongs to.
func (sch *Schedule) Server() *Server { return sch.server }

const scheduleColumns = `sch.schedule_id, sch.name, sch.enabled, sch.freq_type, sch.freq_interval,
       sch.freq_subday_type, sch.freq_subday_interval, sch.freq_relative_interval,
       sch.freq_recurrence_factor, sch.active_start_date, sch.active_end_date,
       sch.active_start_time, sch.active_end_time,
       sch.date_created, sch.date_modified, ISNULL(l.name, ''),
       CONVERT(nvarchar(36), sch.schedule_uid)`

const scheduleFrom = `FROM   msdb.dbo.sysschedules sch
LEFT   JOIN master.sys.server_principals l ON l.sid = sch.owner_sid`

// scheduleProcFrom is scheduleFrom for a login without sysadmin (see
// agentRead): sysschedules_localserver_view, which shows Reader and Operator
// every local schedule and SQLAgentUserRole the ones it owns, and SUSER_SNAME
// for the owner, since server_principals shows such a login only itself.
// Unlike sysschedules it leaves out the schedules a multi-server master sent.
const scheduleProcFrom = `FROM   msdb.dbo.sysschedules_localserver_view sch
OUTER  APPLY (SELECT SUSER_SNAME(sch.owner_sid) AS name) l`

// scheduleRead is the batch a schedule read sends: head (the SELECT and its
// column list) and tail (the WHERE and ORDER BY) around scheduleFrom for a
// sysadmin and scheduleProcFrom for anyone else.
func scheduleRead(head, tail string) string {
	return agentRead("\n"+head+" "+scheduleFrom+tail, "\n"+head+" "+scheduleProcFrom+tail)
}

// scanSchedule scans one row shaped like scheduleColumns into a new Schedule.
func scanSchedule(s *Server, scan func(dest ...any) error) (*Schedule, error) {
	sch := &Schedule{server: s}
	var startDate, endDate int
	if err := scan(
		&sch.ID, &sch.Name, &sch.Enabled, &sch.FreqType, &sch.FreqInterval,
		&sch.FreqSubdayType, &sch.FreqSubdayInterval, &sch.FreqRelativeInterval,
		&sch.FreqRecurrenceFactor, &startDate, &endDate,
		&sch.ActiveStartTime, &sch.ActiveEndTime,
		&sch.CreateDate, &sch.ModifyDate, &sch.OwnerLoginName, &sch.UID,
	); err != nil {
		return nil, err
	}
	sch.ActiveStartDate = yyyymmddToTime(startDate)
	sch.ActiveEndDate = scheduleEndDate(endDate)
	return sch, nil
}

// Schedules returns every SQL Server Agent schedule defined on the server
// that the login may see: SQLAgentUserRole sees only its own (see
// scheduleProcFrom).
func (s *Server) Schedules(ctx context.Context) ([]*Schedule, error) {
	q := scheduleRead("SELECT "+scheduleColumns, " ORDER BY sch.name")

	rows, err := s.query(ctx, q)
	return scanRows(rows, err, "list schedules", func(scan func(...any) error) (*Schedule, error) {
		return scanSchedule(s, scan)
	})
}

// ScheduleByName returns the schedule named name.
//
// Schedule names are not unique — msdb puts no constraint on
// sysschedules.name — so a name two or more schedules share returns an error
// wrapping ErrAmbiguous rather than one of them: a write through an arbitrary
// match would change or drop a different schedule from the one meant. A
// caller holding a schedule_id (a list row, an Object Explorer node) reads
// with ScheduleByID instead.
func (s *Server) ScheduleByName(ctx context.Context, name string) (*Schedule, error) {
	q := scheduleRead("SELECT TOP (2) "+scheduleColumns, " WHERE sch.name = @p1 ORDER BY sch.schedule_id")

	rows, err := s.query(ctx, q, name)
	found, err := scanRows(rows, err, "schedule by name", func(scan func(...any) error) (*Schedule, error) {
		return scanSchedule(s, scan)
	})
	switch {
	case err != nil:
		return nil, err
	case len(found) == 0:
		return nil, notFoundf("gosmo: schedule %q not found", name)
	case len(found) > 1:
		return nil, fmt.Errorf("gosmo: schedule %q: %w: two or more schedules share it, use ScheduleByID", name, ErrAmbiguous)
	}
	return found[0], nil
}

// ScheduleByID returns the schedule whose msdb schedule_id is id — the one
// lookup that always names exactly one schedule (see ScheduleByName).
func (s *Server) ScheduleByID(ctx context.Context, id int) (*Schedule, error) {
	q := scheduleRead("SELECT "+scheduleColumns, " WHERE sch.schedule_id = @p1")

	return readByName(ctx, s, scanSchedule, q, []any{id},
		notFoundf("gosmo: schedule id %d not found", id), fmt.Sprintf("read schedule id %d", id))
}

// ScheduleByUID returns the schedule whose schedule_uid is uid, a GUID: what
// Policy.ScheduleUID holds.
func (s *Server) ScheduleByUID(ctx context.Context, uid string) (*Schedule, error) {
	if !isGUID(uid) {
		return nil, invalidf("gosmo: read schedule: %q is not a GUID", uid)
	}
	q := scheduleRead("SELECT "+scheduleColumns, " WHERE sch.schedule_uid = CONVERT(uniqueidentifier, @p1)")
	return readByName(ctx, s, scanSchedule, q, []any{uid},
		notFoundf("gosmo: schedule uid %s not found", uid), fmt.Sprintf("read schedule uid %s", uid))
}

var guidPattern = regexp.MustCompile(`^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)

func isGUID(s string) bool { return guidPattern.MatchString(s) }

// ScheduleRef returns a lightweight handle for a shared schedule by name,
// without querying msdb — the schedule-side counterpart of Server.DatabaseRef.
// ID, FreqType, ActiveStartDate and every other cached field stay at their
// zero value; ScheduleByID or ScheduleByName is what populates them.
//
// Every write method works from this handle: with no ID, each addresses the
// schedule by name (Alter, Drop, Job.AttachSchedule/DetachSchedule), which
// msdb refuses (Msg 14371) once two schedules share it. It is the form to use
// when there is nothing to read yet: under a WithScript-derived context,
// ScheduleByName's lookup is a real read, so a schedule whose sp_add_schedule
// was merely collected is not there to find.
func (s *Server) ScheduleRef(name string) *Schedule {
	return &Schedule{server: s, Name: name}
}

// key renders the argument that addresses sch in an msdb schedule procedure:
// @schedule_id where sch has one, since names are not unique, else nameParam
// (@schedule_name, or sp_update_schedule's @name) — the only key a
// ScheduleRef carries — with the name bound through args.
func (sch *Schedule) key(args *boundArgs, nameParam string) string {
	if sch.ID != 0 {
		return fmt.Sprintf("@schedule_id = %d", sch.ID)
	}
	return nameParam + " = " + args.str(sch.Name)
}

// id returns the schedule's schedule_id, looking it up by name on a
// ScheduleRef rather than binding 0, which answers "no children". The id is
// not cached on the handle. A name no schedule or several schedules hold is
// ScheduleByName's ErrNotFound or ErrAmbiguous.
func (sch *Schedule) id(ctx context.Context) (int, error) {
	if sch.ID != 0 {
		return sch.ID, nil
	}
	found, err := sch.server.ScheduleByName(ctx, sch.Name)
	if err != nil {
		return 0, err
	}
	return found.ID, nil
}

// CreateScheduleRequest describes a new shared schedule.
type CreateScheduleRequest struct {
	Name                 string
	Enabled              bool
	FreqType             ScheduleFreqType
	FreqInterval         int
	FreqSubdayType       ScheduleSubdayType
	FreqSubdayInterval   int
	FreqRelativeInterval int
	FreqRecurrenceFactor int
	// ActiveStartDate defaults to the server's today if the zero Time:
	// @active_start_date is left out and msdb fills it in, so a client in
	// another time zone than the server cannot shift it by a day.
	ActiveStartDate time.Time
	// ActiveEndDate means "no end date" if the zero Time.
	ActiveEndDate time.Time
	// ActiveStartTime and ActiveEndTime are HHMMSS integers. A zero
	// ActiveEndTime is sent as 0, which msdb stores as 235959 (end of day).
	ActiveStartTime int
	ActiveEndTime   int
	OwnerLoginName  string
	// UID is the schedule_uid to give the schedule, a GUID; empty lets msdb
	// make one. The server refuses one that a schedule already has. It is not
	// used for a job's own schedule (Job.AddSchedule).
	UID string
}

// frequencyArgs renders every field but the name and owner as the
// parameters sp_add_schedule and sp_add_jobschedule share, from @enabled to
// @active_end_time. A zero ActiveStartDate omits @active_start_date, whose
// NULL default both procedures turn into the server's today — the client's
// time.Now() would be a different date either side of the server's midnight.
func (req CreateScheduleRequest) frequencyArgs() string {
	startDate := ""
	if !req.ActiveStartDate.IsZero() {
		startDate = fmt.Sprintf("@active_start_date = %d, ", timeToYYYYMMDD(req.ActiveStartDate))
	}
	return fmt.Sprintf(
		"@enabled = %d, "+
			"@freq_type = %d, @freq_interval = %d, "+
			"@freq_subday_type = %d, @freq_subday_interval = %d, "+
			"@freq_relative_interval = %d, @freq_recurrence_factor = %d, "+
			"%s@active_end_date = %d, "+
			"@active_start_time = %d, @active_end_time = %d",
		boolToInt(req.Enabled),
		int(req.FreqType), req.FreqInterval,
		int(req.FreqSubdayType), req.FreqSubdayInterval,
		req.FreqRelativeInterval, req.FreqRecurrenceFactor,
		startDate, scheduleEndDateRaw(req.ActiveEndDate),
		req.ActiveStartTime, req.ActiveEndTime,
	)
}

// CreateSchedule creates a new shared schedule via sp_add_schedule. The
// returned Schedule is not yet attached to any job — see Job.AttachSchedule.
//
// The new schedule_id comes back through sp_add_schedule's OUTPUT parameter
// and the schedule is read back by it, since another schedule may already
// have the name. The statement is never retried (execScan). Under
// Scripting(ctx) the plain sp_add_schedule is collected and the result is the
// ScheduleRef handle.
func (s *Server) CreateSchedule(ctx context.Context, req CreateScheduleRequest) (*Schedule, error) {
	if req.Name == "" {
		return nil, invalidf("gosmo: create schedule: name is required")
	}
	var args boundArgs
	q := fmt.Sprintf("EXEC msdb.dbo.sp_add_schedule @schedule_name = %s, %s",
		args.str(req.Name), req.frequencyArgs())
	if req.OwnerLoginName != "" {
		q += ", @owner_login_name = " + args.str(req.OwnerLoginName)
	}
	if req.UID != "" {
		q += ", @schedule_uid = " + args.str(req.UID)
	}
	if Scripting(ctx) {
		if _, err := s.exec(ctx, q, args.vals...); err != nil {
			return nil, fmt.Errorf("gosmo: create schedule %q: %w", req.Name, err)
		}
		return s.ScheduleRef(req.Name), nil
	}
	stmt := "DECLARE @schedule_id int;\n" + q + ", @schedule_id = @schedule_id OUTPUT;\nSELECT @schedule_id;"
	var id int
	if err := s.execScan(ctx, stmt, args.vals, &id); err != nil {
		return nil, fmt.Errorf("gosmo: create schedule %q: %w", req.Name, err)
	}
	observeBound(ctx, s, stmt, args.vals)
	handle := s.ScheduleRef(req.Name)
	handle.ID = id
	return createdObject(ctx, handle, func() (*Schedule, error) {
		return s.ScheduleByID(ctx, id)
	})
}

// Rename changes the schedule's name.
func (sch *Schedule) Rename(ctx context.Context, newName string) error {
	return sch.Alter(ctx, ScheduleChanges{Name: &newName})
}

// SetEnabled enables the schedule when on is true and disables it otherwise.
func (sch *Schedule) SetEnabled(ctx context.Context, on bool) error {
	return sch.Alter(ctx, ScheduleChanges{Enabled: &on})
}

// ScheduleFrequency bundles the freq_type cluster of sp_update_schedule's
// parameters — freq_interval's meaning depends on freq_type, so these are
// only meaningful set together, matching how SSMS's own Schedule Properties
// dialog submits its whole Frequency section as one unit.
type ScheduleFrequency struct {
	FreqType             ScheduleFreqType
	FreqInterval         int
	FreqSubdayType       ScheduleSubdayType
	FreqSubdayInterval   int
	FreqRelativeInterval int
	FreqRecurrenceFactor int
}

// Drop deletes the schedule via sp_delete_schedule. SQL Server refuses the
// call (returning a wrapped SQLError) if the schedule is still attached to
// one or more jobs — detach it first via Job.DetachSchedule. A ScheduleRef
// (no ID) is dropped by name.
func (sch *Schedule) Drop(ctx context.Context) error {
	var args boundArgs
	q := "EXEC msdb.dbo.sp_delete_schedule " + sch.key(&args, "@schedule_name")
	if _, err := sch.server.exec(ctx, q, args.vals...); err != nil {
		return fmt.Errorf("gosmo: drop schedule %q: %w", sch.Name, err)
	}
	return nil
}

// Jobs returns every job this schedule is attached to — a "referenced by"
// list. Only JobID/Name/IsEnabled are populated on each returned Job (not
// its activity/history joins), enough for a reference list without the
// extra round trips Server.Jobs pays for. On a ScheduleRef the schedule_id is
// looked up by name first, so a name two schedules share is ErrAmbiguous.
func (sch *Schedule) Jobs(ctx context.Context) ([]*Job, error) {
	q := agentRead(`
SELECT CONVERT(varchar(36), j.job_id), j.name, j.enabled
FROM   msdb.dbo.sysjobs j
JOIN   msdb.dbo.sysjobschedules js ON js.job_id = j.job_id
WHERE  js.schedule_id = @p1
ORDER  BY j.name`, jobScheduleProcTable+`
DECLARE @job uniqueidentifier;
DECLARE agent_jobs CURSOR LOCAL FAST_FORWARD FOR SELECT job_id FROM msdb.dbo.sysjobs_view;
OPEN agent_jobs;
FETCH NEXT FROM agent_jobs INTO @job;
WHILE @@FETCH_STATUS = 0
BEGIN`+jobScheduleProcFill+`
  FETCH NEXT FROM agent_jobs INTO @job;
END;
CLOSE agent_jobs;
DEALLOCATE agent_jobs;
SELECT CONVERT(varchar(36), j.job_id), j.name, j.enabled
FROM   msdb.dbo.sysjobs_view j
JOIN   @js js ON js.job_id = j.job_id
WHERE  js.schedule_id = @p1
ORDER  BY j.name`)

	id, err := sch.id(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := sch.server.query(ctx, q, id)
	return scanRows(rows, err, fmt.Sprintf("jobs for schedule %q", sch.Name), func(scan func(...any) error) (*Job, error) {
		j := &Job{server: sch.server}
		if err := scan(&j.JobID, &j.Name, &j.IsEnabled); err != nil {
			return nil, err
		}
		return j, nil
	})
}

// jobScheduleProcTable declares @js, sp_help_jobschedule's result set plus
// the job it was read for: the only route to sysjobschedules for a login
// without sysadmin (see agentRead). jobScheduleProcFill adds the schedules of
// the job in @job.
const jobScheduleProcTable = `
DECLARE @js TABLE (schedule_id int, name sysname, enabled int, freq_type int,
  freq_interval int, freq_subday_type int, freq_subday_interval int,
  freq_relative_interval int, freq_recurrence_factor int, active_start_date int,
  active_end_date int, active_start_time int, active_end_time int, date_created datetime,
  schedule_description nvarchar(max), next_run_date int, next_run_time int,
  schedule_uid uniqueidentifier, job_count int, job_id uniqueidentifier NULL);`

const jobScheduleProcFill = `
  INSERT INTO @js (schedule_id, name, enabled, freq_type, freq_interval, freq_subday_type,
                   freq_subday_interval, freq_relative_interval, freq_recurrence_factor,
                   active_start_date, active_end_date, active_start_time, active_end_time,
                   date_created, schedule_description, next_run_date, next_run_time,
                   schedule_uid, job_count)
  EXECUTE msdb.dbo.sp_help_jobschedule @job_id = @job;
  UPDATE @js SET job_id = @job WHERE job_id IS NULL;`

// jobScheduleProcColumns is scheduleColumns over @js, for Job.Schedules
// without sysadmin. sp_help_jobschedule returns neither the owner nor the
// modify date, so those come from sysschedules_localserver_view — which
// hides from a SQLAgentUserRole member a schedule another login owns, one a
// sysadmin attached to its job. Such a schedule reads with no owner and its
// creation date as ModifyDate.
const jobScheduleProcColumns = `js.schedule_id, js.name, js.enabled, js.freq_type, js.freq_interval,
       js.freq_subday_type, js.freq_subday_interval, js.freq_relative_interval,
       js.freq_recurrence_factor, js.active_start_date, js.active_end_date,
       js.active_start_time, js.active_end_time,
       js.date_created, ISNULL(sch.date_modified, js.date_created), ISNULL(l.name, ''),
       CONVERT(nvarchar(36), js.schedule_uid)`

// Schedules returns every schedule attached to the job. On a JobRef the job
// is looked up by name first (see Server.JobRef).
func (j *Job) Schedules(ctx context.Context) ([]*Schedule, error) {
	q := agentRead("\nSELECT "+scheduleColumns+" "+scheduleFrom+`
JOIN   msdb.dbo.sysjobschedules js ON js.schedule_id = sch.schedule_id
WHERE  js.job_id = @p1
ORDER  BY sch.name`, jobScheduleProcTable+`
DECLARE @job uniqueidentifier = @p1;`+jobScheduleProcFill+`
SELECT `+jobScheduleProcColumns+`
FROM   @js js
LEFT   JOIN msdb.dbo.sysschedules_localserver_view sch ON sch.schedule_id = js.schedule_id
OUTER  APPLY (SELECT SUSER_SNAME(sch.owner_sid) AS name) l
ORDER  BY js.name`)

	what := fmt.Sprintf("schedules for job %q", j.Name)
	id, err := j.id(ctx, what)
	if err != nil {
		return nil, err
	}
	rows, err := j.server.query(ctx, q, id)
	return scanRows(rows, err, what, func(scan func(...any) error) (*Schedule, error) {
		return scanSchedule(j.server, scan)
	})
}

// AttachSchedule attaches an existing shared schedule to the job — as
// opposed to AddSchedule, which creates a brand-new schedule and attaches
// it in one step. sch is addressed by its ID, or by name when it has none (a
// ScheduleRef), which msdb refuses once two schedules share the name.
func (j *Job) AttachSchedule(ctx context.Context, sch *Schedule) error {
	var args boundArgs
	q := "EXEC msdb.dbo.sp_attach_schedule @job_name = " + args.str(j.Name) + ", " + sch.key(&args, "@schedule_name")
	if _, err := j.server.exec(ctx, q, args.vals...); err != nil {
		return fmt.Errorf("gosmo: attach schedule %q to job %q: %w", sch.Name, j.Name, err)
	}
	return nil
}

// DetachSchedule detaches a schedule from the job without deleting the
// schedule itself (it may still be shared by other jobs). sch is addressed
// as AttachSchedule addresses it.
func (j *Job) DetachSchedule(ctx context.Context, sch *Schedule) error {
	var args boundArgs
	q := "EXEC msdb.dbo.sp_detach_schedule @job_name = " + args.str(j.Name) + ", " + sch.key(&args, "@schedule_name")
	if _, err := j.server.exec(ctx, q, args.vals...); err != nil {
		return fmt.Errorf("gosmo: detach schedule %q from job %q: %w", sch.Name, j.Name, err)
	}
	return nil
}

// Description renders the schedule's frequency and active-date range as a
// human-readable summary, the same shape SSMS shows at the bottom of its
// own Schedule Properties dialog, e.g. "Occurs every day at 01:00:00.
// Schedule is active from 2026-01-01."
func (sch *Schedule) Description() string {
	freq := sch.frequencyText()
	rangeText := sch.activeRangeText()
	if rangeText == "" {
		return freq + "."
	}
	return freq + ". " + rangeText + "."
}

func (sch *Schedule) frequencyText() string {
	switch sch.FreqType {
	case FreqOnce:
		return fmt.Sprintf("Occurs once on %s at %s", sch.ActiveStartDate.Format("2006-01-02"), formatHHMMSS(sch.ActiveStartTime))
	case FreqAutoStart:
		return "Starts automatically when SQL Server Agent starts"
	case FreqOnIdle:
		return "Starts whenever the CPU becomes idle"
	case FreqDaily:
		return fmt.Sprintf("Occurs %s %s", everyNText(sch.FreqInterval, "day"), sch.subdayText())
	case FreqWeekly:
		days := weekdayListText(sch.FreqInterval)
		return fmt.Sprintf("Occurs %s on %s %s", everyNText(sch.FreqRecurrenceFactor, "week"), days, sch.subdayText())
	case FreqMonthly:
		return fmt.Sprintf("Occurs on day %d of %s %s", sch.FreqInterval, everyNText(sch.FreqRecurrenceFactor, "month"), sch.subdayText())
	case FreqMonthlyRelative:
		rel := relativeText(sch.FreqRelativeInterval)
		day := weekdayName(sch.FreqInterval)
		return fmt.Sprintf("Occurs the %s %s of %s %s", rel, day, everyNText(sch.FreqRecurrenceFactor, "month"), sch.subdayText())
	default:
		return "Occurs on an unspecified schedule"
	}
}

func (sch *Schedule) subdayText() string {
	switch sch.FreqSubdayType {
	case SubdayMinutes:
		return fmt.Sprintf("every %d minute(s) between %s and %s", sch.FreqSubdayInterval, formatHHMMSS(sch.ActiveStartTime), formatHHMMSS(sch.ActiveEndTime))
	case SubdayHours:
		return fmt.Sprintf("every %d hour(s) between %s and %s", sch.FreqSubdayInterval, formatHHMMSS(sch.ActiveStartTime), formatHHMMSS(sch.ActiveEndTime))
	case SubdaySeconds:
		return fmt.Sprintf("every %d second(s) between %s and %s", sch.FreqSubdayInterval, formatHHMMSS(sch.ActiveStartTime), formatHHMMSS(sch.ActiveEndTime))
	default: // SubdayOnce, or unset
		return "at " + formatHHMMSS(sch.ActiveStartTime)
	}
}

func (sch *Schedule) activeRangeText() string {
	// FreqOnce's single trigger date is already stated in frequencyText;
	// FreqAutoStart/FreqOnIdle have no date range at all — SSMS's own
	// summary line omits the "active from" clause for all three.
	if sch.FreqType == FreqOnce || sch.FreqType == FreqAutoStart || sch.FreqType == FreqOnIdle {
		return ""
	}
	start := sch.ActiveStartDate.Format("2006-01-02")
	if sch.ActiveEndDate.IsZero() {
		return fmt.Sprintf("Schedule is active from %s", start)
	}
	return fmt.Sprintf("Schedule is active from %s to %s", start, sch.ActiveEndDate.Format("2006-01-02"))
}

// everyNText renders a recurrence factor as "every day"/"every 3 days".
func everyNText(n int, unit string) string {
	if n <= 1 {
		return "every " + unit
	}
	return fmt.Sprintf("every %d %ss", n, unit)
}

// weekdayListText renders a FreqWeekly weekday bitmask as "Monday,
// Wednesday, Friday".
func weekdayListText(mask int) string {
	names := []struct {
		bit  int
		name string
	}{
		{WeekdaySunday, "Sunday"}, {WeekdayMonday, "Monday"}, {WeekdayTuesday, "Tuesday"},
		{WeekdayWednesday, "Wednesday"}, {WeekdayThursday, "Thursday"}, {WeekdayFriday, "Friday"},
		{WeekdaySaturday, "Saturday"},
	}
	var days []string
	for _, wd := range names {
		if mask&wd.bit != 0 {
			days = append(days, wd.name)
		}
	}
	if len(days) == 0 {
		return "no days"
	}
	return strings.Join(days, ", ")
}

// weekdayName renders a single FreqMonthlyRelative day code (sequential
// 1=Sunday..7=Saturday, plus the three RelativeDayDay/Weekday/WeekendDay
// special values — not FreqWeekly's bitmask).
func weekdayName(code int) string {
	switch code {
	case RelativeDaySunday:
		return "Sunday"
	case RelativeDayMonday:
		return "Monday"
	case RelativeDayTuesday:
		return "Tuesday"
	case RelativeDayWednesday:
		return "Wednesday"
	case RelativeDayThursday:
		return "Thursday"
	case RelativeDayFriday:
		return "Friday"
	case RelativeDaySaturday:
		return "Saturday"
	case RelativeDayDay:
		return "day"
	case RelativeDayWeekday:
		return "weekday"
	case RelativeDayWeekendDay:
		return "weekend day"
	default:
		return "day"
	}
}

// relativeText renders a FreqMonthlyRelative FreqRelativeInterval value.
func relativeText(n int) string {
	switch n {
	case RelativeFirst:
		return "first"
	case RelativeSecond:
		return "second"
	case RelativeThird:
		return "third"
	case RelativeFourth:
		return "fourth"
	case RelativeLast:
		return "last"
	default:
		return "first"
	}
}

// ============================================================
// Date/time helpers for sysschedules integer columns
// ============================================================

// yyyymmddToTime converts msdb's YYYYMMDD-encoded integer date columns to
// time.Time. 0 maps to the zero Time.
func yyyymmddToTime(n int) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return parseSQLAgentDate(n, 0)
}

// timeToYYYYMMDD is the inverse of yyyymmddToTime.
func timeToYYYYMMDD(t time.Time) int {
	if t.IsZero() {
		return 0
	}
	return t.Year()*10000 + int(t.Month())*100 + t.Day()
}

// scheduleEndDate converts a raw sysschedules.active_end_date value to
// time.Time, treating both 0 and the noEndDateYYYYMMDD sentinel as "no end
// date" (the zero Time).
func scheduleEndDate(raw int) time.Time {
	if raw == 0 || raw == noEndDateYYYYMMDD {
		return time.Time{}
	}
	return yyyymmddToTime(raw)
}

// scheduleEndDateRaw is the inverse of scheduleEndDate: the zero Time
// becomes the noEndDateYYYYMMDD sentinel.
func scheduleEndDateRaw(t time.Time) int {
	if t.IsZero() {
		return noEndDateYYYYMMDD
	}
	return timeToYYYYMMDD(t)
}

// formatHHMMSS renders an msdb HHMMSS-encoded integer time-of-day column
// (e.g. sysschedules.active_start_time) as "HH:MM:SS".
func formatHHMMSS(n int) string {
	h, m, s := n/10000, (n%10000)/100, n%100
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}
