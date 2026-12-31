package model

// The numbers are those of the enumerations of Microsoft.SqlServer.Dac.Model.

// ForeignKeyAction is what a delete or an update of the parent row does.
type ForeignKeyAction int

const (
	NoAction ForeignKeyAction = iota
	Cascade
	SetNull
	SetDefault
)

// CompressionLevel is the compression of a partition.
type CompressionLevel int

const (
	CompressNone CompressionLevel = iota
	CompressRow
	CompressPage
	CompressColumnStore
	CompressColumnStoreArchive
)

// LockEscalation is a table's LOCK_ESCALATION.
type LockEscalation int

const (
	EscalateToTable LockEscalation = iota
	EscalateNever
	EscalateAuto
)

// Durability is a memory-optimized table's DURABILITY.
type Durability int

const (
	SchemaAndData Durability = iota
	SchemaOnly
)

// GeneratedAlways tells the period columns of a temporal table.
type GeneratedAlways int

const (
	NotGenerated GeneratedAlways = iota
	RowStart
	RowEnd
)

// PartitionRange is the side of a boundary value that the value itself is on.
type PartitionRange int

const (
	RangeLeft  PartitionRange = 1
	RangeRight PartitionRange = 2
)

// SecondaryXMLIndex is what a secondary XML index is for.
type SecondaryXMLIndex int

const (
	XMLForPath     SecondaryXMLIndex = 1
	XMLForProperty SecondaryXMLIndex = 2
	XMLForValue    SecondaryXMLIndex = 3
)

// Tessellation is the scheme of a spatial index.
type Tessellation int

// The two automatic schemes are not told from each other: the file leaves both
// out, and the type of the column decides.
const (
	AutoGrid      Tessellation = 0
	GeometryGrid  Tessellation = 1
	GeographyGrid Tessellation = 2
)

// GridDensity is the density of one level of a spatial index's grid.
type GridDensity int

const (
	GridNone GridDensity = iota // of an automatic grid
	GridLow
	GridMedium
	GridHigh
)

// XMLStyle is what a typed XML column accepts.
type XMLStyle int

const (
	XMLContent  XMLStyle = 1 // also when the file says nothing
	XMLDocument XMLStyle = 2
)

// TriggerType is when a trigger runs.
type TriggerType int

const (
	TriggerFor       TriggerType = 1
	TriggerAfter     TriggerType = 2
	TriggerInsteadOf TriggerType = 3
)

// TriggerOrder is a trigger's place, as sp_settriggerorder sets it.
type TriggerOrder int

const (
	OrderNone TriggerOrder = iota
	OrderFirst
	OrderLast
)

// PermissionAction is GRANT or DENY.
type PermissionAction int

const (
	Grant PermissionAction = iota
	Deny
)

// PredicateType is the kind of a security predicate.
type PredicateType int

const (
	FilterPredicate PredicateType = iota
	BlockPredicate
)

// PredicateOperation is what a block predicate watches.
type PredicateOperation int

const (
	BlockAll PredicateOperation = iota
	AfterInsert
	AfterUpdate
	BeforeUpdate
	BeforeDelete
)

// AuthenticationType is how a user is known.
type AuthenticationType int

const (
	AuthenticationNone AuthenticationType = iota
	AuthenticationInstance
	AuthenticationDatabase
	AuthenticationWindows
	AuthenticationExternal
)

// RetentionUnit is the unit of a temporal table's history retention, as in
// sys.tables.
type RetentionUnit int

const (
	RetentionInfinite RetentionUnit = -1
	RetentionNone     RetentionUnit = 0 // the file does not say
	RetentionDays     RetentionUnit = 3
	RetentionWeeks    RetentionUnit = 4
	RetentionMonths   RetentionUnit = 5
	RetentionYears    RetentionUnit = 6
)

// GraphType is the part of a graph column, as graph_type in sys.columns.
type GraphType int

const (
	GraphNone   GraphType = 0
	GraphID     GraphType = 2 // $node_id or $edge_id
	GraphFromID GraphType = 5
	GraphToID   GraphType = 8
)

// RecoveryModel is a database's RECOVERY.
type RecoveryModel int

const (
	RecoverySimple     RecoveryModel = 1
	RecoveryBulkLogged RecoveryModel = 2
	RecoveryFull       RecoveryModel = 3
)

// PageVerify is a database's PAGE_VERIFY.
type PageVerify int

const (
	PageVerifyChecksum PageVerify = 1
	PageVerifyTornPage PageVerify = 2
	PageVerifyNone     PageVerify = 3
)

// QueryStoreState is the operation mode of the Query Store.
type QueryStoreState int

const (
	QueryStoreOff QueryStoreState = iota
	QueryStoreReadOnly
	QueryStoreReadWrite
)

// QueryStoreCapture is the Query Store's QUERY_CAPTURE_MODE.
type QueryStoreCapture int

const (
	CaptureAll  QueryStoreCapture = 1
	CaptureAuto QueryStoreCapture = 2
	CaptureNone QueryStoreCapture = 3
)

// DelayedDurability is a database's DELAYED_DURABILITY.
type DelayedDurability int

const (
	DelayedDisabled DelayedDurability = iota
	DelayedAllowed
	DelayedForced
)

// Parameterization is a database's PARAMETERIZATION.
type Parameterization int

const (
	ParameterizationSimple Parameterization = 1
	ParameterizationForced Parameterization = 2
)

// ServiceBrokerOption is the state of a database's Service Broker.
type ServiceBrokerOption int

const (
	BrokerEnabled  ServiceBrokerOption = 1
	BrokerDisabled ServiceBrokerOption = 2
)
