package model

// DatabaseOptions is the element of type SqlDatabaseOptions. The permissions and
// extended properties of the database refer to it by its number.
//
// A field that is a pointer is nil when the file does not say. What the server
// then does depends on its version, or for the settings of secondary replicas on
// that of the primary.
type DatabaseOptions struct {
	*Element
	Collation                               string `dac:"required"`
	CompatibilityMode                       int    // 0: that of the platform
	DefaultFilegroup                        *Reference
	DefaultLanguage                         string
	DefaultFullTextLanguage                 string
	RecoveryMode                            RecoveryModel       `dac:"default=3"`
	PageVerifyMode                          PageVerify          `dac:"default=1"`
	ParameterizationOption                  Parameterization    `dac:"default=1"`
	ServiceBrokerOption                     ServiceBrokerOption `dac:"default=2"`
	DelayedDurabilityMode                   DelayedDurability
	TargetRecoveryTimePeriod                int // in seconds
	IsAnsiNullDefaultOn                     bool
	IsAnsiNullsOn                           bool
	IsAnsiPaddingOn                         bool `dac:"default=True"`
	IsAnsiWarningsOn                        bool
	IsArithAbortOn                          bool
	IsConcatNullYieldsNullOn                bool
	IsNumericRoundAbortOn                   bool
	IsQuotedIdentifierOn                    bool `dac:"default=True"`
	IsRecursiveTriggersOn                   bool
	IsCursorCloseOnCommitOn                 bool
	IsCursorDefaultScopeGlobal              bool
	IsAutoCloseOn                           bool
	IsAutoShrinkOn                          bool
	IsAutoCreateStatisticsOn                bool `dac:"default=True"`
	IsAutoUpdateStatisticsOn                bool `dac:"default=True"`
	IsAutoUpdateStatisticsAsyncOn           bool
	IsDateCorrelationOptimizationOn         bool
	IsTornPageProtectionOn                  bool `dac:"default=True"` // PageVerifyMode says it better
	IsFullTextEnabled                       bool
	IsDBChainingOn                          bool
	IsTrustworthyOn                         bool
	IsBrokerPriorityHonored                 bool
	IsMemoryOptimizedElevatedToSnapshot     bool
	IsAllowSnapshotIsolation                bool
	IsReadCommittedSnapshot                 bool
	IsAcceleratedDatabaseRecoveryOn         *bool
	TemporalHistoryRetentionEnabled         bool `dac:"default=True"`
	IsChangeTrackingOn                      bool
	IsChangeTrackingAutoCleanupOn           bool `dac:"default=True"`
	ChangeTrackingRetentionPeriod           int  `dac:"default=2"`
	QueryStoreDesiredState                  *QueryStoreState
	QueryStoreCaptureMode                   *QueryStoreCapture
	QueryStoreMaxStorageSize                *int // in MB
	QueryStoreFlushInterval                 *int // in seconds
	QueryStoreIntervalLength                *int // in minutes
	QueryStoreMaxPlansPerQuery              *int
	QueryStoreStaleQueryThreshold           *int // in days; 367 in the packages of projects
	MaxDop                                  int
	MaxDopForSecondary                      *int
	LegacyCardinalityEstimation             bool
	LegacyCardinalityEstimationForSecondary *bool
	ParameterSniffing                       bool `dac:"default=True"`
	ParameterSniffingForSecondary           *bool
	QueryOptimizerHotfixes                  bool
	QueryOptimizerHotfixesForSecondary      *bool
}

// Schema is an element of type SqlSchema.
type Schema struct {
	*Element
	Authorizer *Reference
}

// Role is an element of type SqlRole.
type Role struct {
	*Element
	Authorizer *Reference
}

// ApplicationRole is an element of type SqlApplicationRole. Password is a random
// one that Microsoft puts there, not the role's.
type ApplicationRole struct {
	*Element
	Password string
}

// RoleMembership is an element of type SqlRoleMembership.
type RoleMembership struct {
	*Element
	Role   Reference `dac:"required"`
	Member Reference `dac:"required"`
}

// User is an element of type SqlUser.
type User struct {
	*Element
	Login                 *Reference
	LoginIdentifierScript Script // the name of the login
	IsWithoutLogin        bool
	AuthenticationType    AuthenticationType
	DefaultSchema         *Reference
}

// Login is an element of type SqlLogin. Password is a random one that Microsoft
// puts there, not the login's.
type Login struct {
	*Element
	Password string
}

// Permission is an element of type SqlPermissionStatement. Permission is a number
// of PermissionType in Microsoft.SqlServer.Dac.Model, 2 for SELECT.
type Permission struct {
	*Element
	Permission        int        `dac:"required"`
	Grantee           Reference  `dac:"required"`
	SecuredObject     Reference  `dac:"required"`
	Grantor           *Reference // nil: dbo
	PermissionAction  PermissionAction
	IsWithGrantOption bool
}

// ExtendedProperty is an element of type SqlExtendedProperty. Value is a T-SQL
// literal.
type ExtendedProperty struct {
	*Element
	Host  Reference `dac:"required"`
	Value Script    `dac:"required"`
}

// SecurityPolicy is an element of type SqlSecurityPolicy.
type SecurityPolicy struct {
	*Element
	Schema            Reference `dac:"required"`
	Predicates        []SecurityPredicate
	Enabled           bool `dac:"default=True"`
	NotForReplication bool
	IsSchemaBound     bool `dac:"default=True"`
}

// SecurityPredicate is an element of type SqlSecurityPredicate.
type SecurityPredicate struct {
	*Element
	TargetObject     Reference `dac:"required"`
	BodyScript       Script    `dac:"required"`
	BodyDependencies []Entry
	PredicateType    PredicateType
	Operation        PredicateOperation
}

// MessageType is an element of type SqlMessageType. ValidationMethod is 0 for
// NONE and 3 for WELL_FORMED_XML.
type MessageType struct {
	*Element
	Authorizer       *Reference
	ValidationMethod int
}

// Contract is an element of type SqlContract.
type Contract struct {
	*Element
	Authorizer *Reference
	Messages   []ContractMessage `dac:"required"`
}

// ContractMessage is an element of type SqlContractMessageSpecifier. SentBy is 1
// for the initiator and 2 for the target.
type ContractMessage struct {
	*Element
	MessageType Reference `dac:"required"`
	SentBy      int
}

// Queue is an element of type SqlQueue. Its columns are the same for every queue.
type Queue struct {
	*Element
	Schema                         Reference `dac:"required"`
	Columns                        []Column
	IsStatusOn                     bool `dac:"default=True"`
	IsRetentionOn                  bool
	IsPoisonMessageHandlingEnabled bool `dac:"default=True"`
	IsActivationOn                 bool
	ActivationProcedure            *Reference
	MaxQueueReaders                int
	IsOwner                        bool // EXECUTE AS OWNER
	Filegroup                      *Reference
}

// Service is an element of type SqlService.
type Service struct {
	*Element
	Authorizer *Reference
	Queue      Reference `dac:"required"`
	Contracts  []Reference
}

// BrokerPriority is an element of type SqlBrokerPriority.
type BrokerPriority struct {
	*Element
	Contract      *Reference
	PriorityLevel int `dac:"default=5"`
}

// RemoteServiceBinding is an element of type SqlRemoteServiceBinding.
type RemoteServiceBinding struct {
	*Element
	Authorizer    *Reference
	WithUser      Reference `dac:"required"`
	Service       string    `dac:"required"`
	IsAnonymousOn bool
}
