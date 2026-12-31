package model

// TableType is an element of type SqlTableType.
type TableType struct {
	*Element
	Schema            Reference  `dac:"required"`
	Columns           []*Element `dac:"required"` // TableTypeColumn or TableTypeComputedColumn
	Constraints       []*Element // TableTypePrimaryKey, TableTypeUnique, TableTypeCheck or TableTypeDefault
	Indexes           []TableTypeIndex
	IsMemoryOptimized bool
}

// TableTypeColumn is an element of type SqlTableTypeSimpleColumn. Unlike a
// table's, it is NOT NULL when the file says nothing.
type TableTypeColumn struct {
	*Element
	TypeSpecifier     DataType `dac:"required"`
	IsNullable        bool
	Collation         string
	IsIdentity        bool
	IdentitySeed      Number `dac:"default=1"`
	IdentityIncrement Number `dac:"default=1"`
	IsRowGuidColumn   bool
}

// TableTypeComputedColumn is an element of type SqlTableTypeComputedColumn.
type TableTypeComputedColumn struct {
	*Element
	ExpressionScript       Script `dac:"required"`
	ExpressionDependencies []Entry
	IsPersisted            bool
	IsPersistedNullable    *bool
}

// TableTypePrimaryKey is an element of type SqlTableTypePrimaryKeyConstraint.
type TableTypePrimaryKey struct {
	*Element
	ColumnSpecifications []IndexedColumn `dac:"required"`
	IsClustered          bool            // unlike a table's, not unless the file says so
	DoIgnoreDuplicateKey bool
}

// TableTypeUnique is an element of type SqlTableTypeUniqueConstraint.
type TableTypeUnique struct {
	*Element
	ColumnSpecifications []IndexedColumn `dac:"required"`
	IsClustered          bool
	DoIgnoreDuplicateKey bool
}

// TableTypeCheck is an element of type SqlTableTypeCheckConstraint.
type TableTypeCheck struct {
	*Element
	CheckExpressionScript Script `dac:"required"`
}

// TableTypeDefault is an element of type SqlTableTypeDefaultConstraint.
type TableTypeDefault struct {
	*Element
	ForColumn               Reference `dac:"required"`
	DefaultExpressionScript Script    `dac:"required"`
}

// TableTypeIndex is an element of type SqlTableTypeIndex. Microsoft's Extract
// does not write that one is clustered.
type TableTypeIndex struct {
	*Element
	ColumnSpecifications []IndexedColumn `dac:"required"`
	IsUnique             bool
}

// AliasType is an element of type SqlUserDefinedDataType.
type AliasType struct {
	*Element
	Schema           Reference `dac:"required"`
	Type             Reference `dac:"required"`
	IsNullable       bool      `dac:"default=True"`
	Length           int
	IsMax            bool
	Precision, Scale int // as in [DataType]
}

// XMLSchemaCollection is an element of type SqlXmlSchemaCollection.
type XMLSchemaCollection struct {
	*Element
	Schema           Reference `dac:"required"`
	SchemaExpression Script    `dac:"required"`
}

// Sequence is an element of type SqlSequence.
type Sequence struct {
	*Element
	Schema        Reference `dac:"required"`
	TypeSpecifier DataType  `dac:"required"`
	Increment     Number    `dac:"default=1"`
	// StartValue is empty for the server's default: the lowest value of an
	// ascending sequence, the highest of a descending one.
	StartValue                   Number
	HasNoMinValue, HasNoMaxValue bool `dac:"default=True"`
	MinValue, MaxValue           Number
	IsCycling                    bool
	IsCached                     bool `dac:"default=True"`
	CacheSize                    int  // 0: the server's default
}

// Synonym is an element of type SqlSynonym.
type Synonym struct {
	*Element
	Schema          Reference `dac:"required"`
	ForObjectScript Script    `dac:"required"`
	ForObject       Entry
}

// Rule is an element of type SqlRule, of CREATE RULE. ExpressionScript is the
// whole statement.
type Rule struct {
	*Element
	Schema           Reference `dac:"required"`
	ExpressionScript Script    `dac:"required"`
	BoundTargets     []Reference
}

// Default is an element of type SqlDefault, of CREATE DEFAULT.
type Default struct {
	*Element
	Schema           Reference `dac:"required"`
	ExpressionScript Script    `dac:"required"`
	BoundTargets     []Reference
}

// SQLView is an element of type SqlView. [Element.ModuleText] has the
// statement.
type SQLView struct {
	*Element
	Schema                    Reference `dac:"required"`
	QueryScript               Script    `dac:"required"`
	Columns                   []ComputedColumn
	QueryDependencies         []Entry
	IsAnsiNullsOn             bool
	IsSchemaBound             bool
	IsMetadataReported        bool
	IsWithCheckOption         bool
	IsColumnExplicitlyDefined bool
}

// Procedure is an element of type SqlProcedure.
type Procedure struct {
	*Element
	Schema               Reference `dac:"required"`
	BodyScript           Script    `dac:"required"`
	Parameters           []Parameter
	BodyDependencies     []Entry
	DynamicObjects       []DynamicColumnSource
	IsAnsiNullsOn        bool
	IsQuotedIdentifierOn bool `dac:"default=True"`
	IsRecompiled         bool
	IsNativeCompiled     bool
	IsSchemaBound        bool
	IsCaller             bool       `dac:"default=True"` // EXECUTE AS CALLER
	IsOwner              bool       // EXECUTE AS OWNER
	IsSelf               bool       // EXECUTE AS SELF
	User                 *Reference // EXECUTE AS a user
}

// ScalarFunction is an element of type SqlScalarFunction.
type ScalarFunction struct {
	*Element
	Schema                   Reference    `dac:"required"`
	FunctionBody             FunctionBody `dac:"required"`
	Type                     DataType     `dac:"required"` // of the result
	Parameters               []Parameter
	BodyDependencies         []Entry
	IsAnsiNullsOn            bool
	IsQuotedIdentifierOn     bool `dac:"default=True"`
	IsSchemaBound            bool
	DoReturnNullForNullInput bool
	IsCaller                 bool `dac:"default=True"`
	IsOwner                  bool // EXECUTE AS OWNER
	IsSelf                   bool // EXECUTE AS SELF
	User                     *Reference
}

// InlineFunction is an element of type SqlInlineTableValuedFunction.
type InlineFunction struct {
	*Element
	Schema               Reference    `dac:"required"`
	FunctionBody         FunctionBody `dac:"required"`
	Columns              []ComputedColumn
	Parameters           []Parameter
	BodyDependencies     []Entry
	IsAnsiNullsOn        bool
	IsQuotedIdentifierOn bool `dac:"default=True"`
	IsSchemaBound        bool
}

// TableFunction is an element of type SqlMultiStatementTableValuedFunction. The
// constraints of the table it returns are in the head of its text only.
type TableFunction struct {
	*Element
	Schema               Reference    `dac:"required"`
	FunctionBody         FunctionBody `dac:"required"`
	ReturnTableVariable  string       `dac:"required"`
	Columns              []*Element   `dac:"required"` // Column or ComputedColumn
	Parameters           []Parameter
	BodyDependencies     []Entry
	IsAnsiNullsOn        bool
	IsQuotedIdentifierOn bool `dac:"default=True"`
	IsSchemaBound        bool
	IsCaller             bool `dac:"default=True"`
	IsOwner              bool // EXECUTE AS OWNER
	IsSelf               bool // EXECUTE AS SELF
	User                 *Reference
}

// FunctionBody is an element of type SqlScriptFunctionImplementation.
type FunctionBody struct {
	*Element
	BodyScript Script `dac:"required"`
}

// Parameter is an element of type SqlSubroutineParameter.
type Parameter struct {
	*Element
	Type                    DataType `dac:"required"`
	DefaultExpressionScript Script
	IsOutput, IsReadOnly    bool
}

// Trigger is an element of type SqlDmlTrigger.
type Trigger struct {
	*Element
	Parent                                            Reference   `dac:"required"`
	BodyScript                                        Script      `dac:"required"`
	SqlTriggerType                                    TriggerType `dac:"required"`
	IsInsertTrigger, IsUpdateTrigger, IsDeleteTrigger bool
	InsertOrderRestriction                            TriggerOrder
	UpdateOrderRestriction                            TriggerOrder
	DeleteOrderRestriction                            TriggerOrder
	BodyDependencies                                  []Entry
	DynamicObjects                                    []DynamicColumnSource
	IsDisabled, IsNotForReplication                   bool
	IsAnsiNullsOn                                     bool
	IsQuotedIdentifierOn                              bool `dac:"default=True"`
	IsCaller                                          bool `dac:"default=True"`
	IsOwner                                           bool // EXECUTE AS OWNER
	IsSelf                                            bool // EXECUTE AS SELF
	User                                              *Reference
}

// DatabaseTrigger is an element of type SqlDatabaseDdlTrigger.
type DatabaseTrigger struct {
	*Element
	BodyScript           Script         `dac:"required"`
	SqlTriggerType       TriggerType    `dac:"required"`
	EventType            []TriggerEvent `dac:"required"`
	BodyDependencies     []Entry
	DynamicObjects       []DynamicColumnSource
	IsDisabled           bool
	IsAnsiNullsOn        bool
	IsQuotedIdentifierOn bool `dac:"default=True"`
	IsCaller             bool `dac:"default=True"`
	IsSelf               bool // EXECUTE AS SELF
	User                 *Reference
}

// TriggerEvent is an element of type SqlTriggerEventTypeSpecifier. EventType is
// a number of EventType in Microsoft.SqlServer.Dac.Model, 21 for CREATE_TABLE.
type TriggerEvent struct {
	*Element
	EventType int `dac:"required"`
}
