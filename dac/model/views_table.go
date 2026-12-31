package model

import "reflect"

// elementViews gives the struct of each element type known here.
var elementViews = map[string]reflect.Type{
	"SqlTable":                         reflect.TypeFor[Table](),
	"SqlSimpleColumn":                  reflect.TypeFor[Column](),
	"SqlComputedColumn":                reflect.TypeFor[ComputedColumn](),
	"SqlColumnSet":                     reflect.TypeFor[ColumnSet](),
	"SqlTypeSpecifier":                 reflect.TypeFor[DataType](),
	"SqlXmlTypeSpecifier":              reflect.TypeFor[DataType](),
	"SqlVectorTypeSpecifier":           reflect.TypeFor[DataType](),
	"SqlDynamicColumnSource":           reflect.TypeFor[DynamicColumnSource](),
	"SqlPrimaryKeyConstraint":          reflect.TypeFor[PrimaryKey](),
	"SqlUniqueConstraint":              reflect.TypeFor[UniqueConstraint](),
	"SqlForeignKeyConstraint":          reflect.TypeFor[ForeignKey](),
	"SqlCheckConstraint":               reflect.TypeFor[CheckConstraint](),
	"SqlDefaultConstraint":             reflect.TypeFor[DefaultConstraint](),
	"SqlEdgeConstraint":                reflect.TypeFor[EdgeConstraint](),
	"SqlEdgeConstraintClause":          reflect.TypeFor[EdgeConstraintClause](),
	"SqlIndex":                         reflect.TypeFor[TableIndex](),
	"SqlColumnStoreIndex":              reflect.TypeFor[ColumnStoreIndex](),
	"SqlXmlIndex":                      reflect.TypeFor[XMLIndex](),
	"SqlSelectiveXmlIndex":             reflect.TypeFor[SelectiveXMLIndex](),
	"SqlSpatialIndex":                  reflect.TypeFor[SpatialIndex](),
	"SqlIndexedColumnSpecification":    reflect.TypeFor[IndexedColumn](),
	"SqlDataCompressionOption":         reflect.TypeFor[DataCompression](),
	"SqlStatistic":                     reflect.TypeFor[Statistic](),
	"SqlPartitionFunction":             reflect.TypeFor[PartitionFunction](),
	"SqlPartitionScheme":               reflect.TypeFor[PartitionScheme](),
	"SqlPartitionValue":                reflect.TypeFor[PartitionValue](),
	"SqlFilegroup":                     reflect.TypeFor[Filegroup](),
	"SqlFilegroupSpecifier":            reflect.TypeFor[FilegroupSpecifier](),
	"SqlFullTextCatalog":               reflect.TypeFor[FullTextCatalog](),
	"SqlFullTextIndex":                 reflect.TypeFor[FullTextIndex](),
	"SqlFullTextStopList":              reflect.TypeFor[FullTextStopList](),
	"SqlSearchPropertyList":            reflect.TypeFor[SearchPropertyList](),
	"SqlSearchProperty":                reflect.TypeFor[SearchProperty](),
	"SqlFullTextIndexColumnSpecifier":  reflect.TypeFor[FullTextIndexColumn](),
	"SqlPromotedNodePathForSqlType":    reflect.TypeFor[PromotedSQLPath](),
	"SqlPromotedNodePathForXQueryType": reflect.TypeFor[PromotedXQueryPath](),

	"SqlTableType":                           reflect.TypeFor[TableType](),
	"SqlTableTypeSimpleColumn":               reflect.TypeFor[TableTypeColumn](),
	"SqlTableTypeComputedColumn":             reflect.TypeFor[TableTypeComputedColumn](),
	"SqlTableTypePrimaryKeyConstraint":       reflect.TypeFor[TableTypePrimaryKey](),
	"SqlTableTypeUniqueConstraint":           reflect.TypeFor[TableTypeUnique](),
	"SqlTableTypeCheckConstraint":            reflect.TypeFor[TableTypeCheck](),
	"SqlTableTypeDefaultConstraint":          reflect.TypeFor[TableTypeDefault](),
	"SqlTableTypeIndex":                      reflect.TypeFor[TableTypeIndex](),
	"SqlTableTypeIndexedColumnSpecification": reflect.TypeFor[IndexedColumn](),
	"SqlUserDefinedDataType":                 reflect.TypeFor[AliasType](),
	"SqlXmlSchemaCollection":                 reflect.TypeFor[XMLSchemaCollection](),
	"SqlSequence":                            reflect.TypeFor[Sequence](),
	"SqlSynonym":                             reflect.TypeFor[Synonym](),
	"SqlRule":                                reflect.TypeFor[Rule](),
	"SqlDefault":                             reflect.TypeFor[Default](),

	"SqlView":                              reflect.TypeFor[SQLView](),
	"SqlProcedure":                         reflect.TypeFor[Procedure](),
	"SqlScalarFunction":                    reflect.TypeFor[ScalarFunction](),
	"SqlInlineTableValuedFunction":         reflect.TypeFor[InlineFunction](),
	"SqlMultiStatementTableValuedFunction": reflect.TypeFor[TableFunction](),
	"SqlScriptFunctionImplementation":      reflect.TypeFor[FunctionBody](),
	"SqlSubroutineParameter":               reflect.TypeFor[Parameter](),
	"SqlDmlTrigger":                        reflect.TypeFor[Trigger](),
	"SqlDatabaseDdlTrigger":                reflect.TypeFor[DatabaseTrigger](),
	"SqlTriggerEventTypeSpecifier":         reflect.TypeFor[TriggerEvent](),
	"SqlSchema":                            reflect.TypeFor[Schema](),
	"SqlRole":                              reflect.TypeFor[Role](),
	"SqlApplicationRole":                   reflect.TypeFor[ApplicationRole](),
	"SqlRoleMembership":                    reflect.TypeFor[RoleMembership](),
	"SqlUser":                              reflect.TypeFor[User](),
	"SqlLogin":                             reflect.TypeFor[Login](),
	"SqlPermissionStatement":               reflect.TypeFor[Permission](),
	"SqlExtendedProperty":                  reflect.TypeFor[ExtendedProperty](),
	"SqlSecurityPolicy":                    reflect.TypeFor[SecurityPolicy](),
	"SqlSecurityPredicate":                 reflect.TypeFor[SecurityPredicate](),
	"SqlDatabaseOptions":                   reflect.TypeFor[DatabaseOptions](),
	"SqlMessageType":                       reflect.TypeFor[MessageType](),
	"SqlContract":                          reflect.TypeFor[Contract](),
	"SqlContractMessageSpecifier":          reflect.TypeFor[ContractMessage](),
	"SqlQueue":                             reflect.TypeFor[Queue](),
	"SqlService":                           reflect.TypeFor[Service](),
	"SqlBrokerPriority":                    reflect.TypeFor[BrokerPriority](),
	"SqlRemoteServiceBinding":              reflect.TypeFor[RemoteServiceBinding](),
}

var annotationProperties = map[string][]string{
	annNotTrusted:       nil,
	annOnline:           {"Value"},
	annUnresolved:       {"Affinity", "TargetTypeStorage"},
	annInlineConstraint: nil,
	annInlineIndex:      nil,
	annModuleText:       {"Length", "StartLine", "StartColumn", "HeaderContents", "FooterContents", "CreateOffset", "Offset"},
}

var customCategories = []string{"AnsiNulls", "QuotedIdentifier", "CompatibilityMode", "SqlCmdVariables", "Reference"}

// Table is an element of type SqlTable. Its constraints and indexes are elements
// of their own that refer to it.
type Table struct {
	*Element
	Schema                               Reference  `dac:"required"`
	Columns                              []*Element // Column, ComputedColumn or ColumnSet
	IsAnsiNullsOn                        bool
	LockEscalation                       LockEscalation
	IsChangeTrackingOn                   bool
	IsTrackColumnsUpdatedOn              bool
	DynamicObjectForChangeTable          []DynamicColumnSource // CHANGETABLE's columns, with change tracking on
	IsMemoryOptimized                    bool
	Durability                           Durability
	IsNode, IsEdge                       bool
	TemporalSystemVersioningHistoryTable *Reference
	RetentionValue                       int
	RetentionUnit                        RetentionUnit
	Filegroup, FilegroupForTextImage     *Reference // nil: the database's default one
	PartitionScheme, PartitionColumn     *Reference
	DataCompressionOptions               []DataCompression
}

// Column is an element of type SqlSimpleColumn.
type Column struct {
	*Element
	TypeSpecifier                        DataType `dac:"required"`
	IsNullable                           bool     `dac:"default=True"`
	Collation                            string   // empty: the database's
	IsIdentity                           bool
	IdentitySeed                         Number `dac:"default=1"`
	IdentityIncrement                    Number `dac:"default=1"`
	IdentityIsNotForReplication          bool
	IsRowGuidColumn                      bool
	IsSparse                             bool
	IsHidden                             bool
	GeneratedAlwaysType                  GeneratedAlways
	MaskingFunction                      string
	GraphType                            GraphType
	SensitivityLabel, SensitivityLabelId string
	SensitivityInformationType           string
	SensitivityInformationTypeId         string
	SensitivityRank                      int
}

// ComputedColumn is an element of type SqlComputedColumn. The columns of views
// and of inline functions are of this type too, and have no expression.
type ComputedColumn struct {
	*Element
	ExpressionScript       Script
	IsPersisted            bool
	IsPersistedNullable    *bool // of a persisted column; nil when the file does not say
	ExpressionDependencies []Entry
}

// ColumnSet is an element of type SqlColumnSet, the XML column over the sparse
// ones.
type ColumnSet struct {
	*Element
	TypeSpecifier DataType `dac:"required"`
}

// DataType is an element of type SqlTypeSpecifier, SqlXmlTypeSpecifier or
// SqlVectorTypeSpecifier.
type DataType struct {
	*Element
	Type   Reference `dac:"required"`
	Length int       // in characters; 0 when the type has none
	IsMax  bool
	// Precision and Scale are as in the declaration. 0 is a scale of 0 for a type
	// that has one: datetime2 without a scale is written as 7.
	Precision, Scale    int
	XmlStyle            XMLStyle // of xml; 0 when left out, which is CONTENT
	XmlSchemaCollection *Reference
	Dimension           int // of a vector
}

// DynamicColumnSource is an element of type SqlDynamicColumnSource: the columns
// of a table that exists only for a while, such as a procedure's #temp table.
type DynamicColumnSource struct {
	*Element
	Columns []*Element
}

// PrimaryKey is an element of type SqlPrimaryKeyConstraint.
type PrimaryKey struct {
	*Element
	DefiningTable                    Reference       `dac:"required"`
	ColumnSpecifications             []IndexedColumn `dac:"required"`
	IsClustered                      bool            `dac:"default=True"`
	FillFactor                       int
	IsPadded                         bool
	DoIgnoreDuplicateKey             bool
	DoAllowRowLocks                  bool `dac:"default=True"`
	DoAllowPageLocks                 bool `dac:"default=True"`
	DoRecomputeStatistics            bool `dac:"default=True"`
	DoOptimizeForSequentialKey       bool
	IsHash                           bool
	BucketCount                      int
	Filegroup                        *Reference
	PartitionScheme, PartitionColumn *Reference
	DataCompressionOptions           []DataCompression
}

// UniqueConstraint is an element of type SqlUniqueConstraint.
type UniqueConstraint struct {
	*Element
	DefiningTable                    Reference       `dac:"required"`
	ColumnSpecifications             []IndexedColumn `dac:"required"`
	IsClustered                      bool
	FillFactor                       int
	IsPadded                         bool
	DoIgnoreDuplicateKey             bool
	DoAllowRowLocks                  bool `dac:"default=True"`
	DoAllowPageLocks                 bool `dac:"default=True"`
	DoRecomputeStatistics            bool `dac:"default=True"`
	DoOptimizeForSequentialKey       bool
	Filegroup                        *Reference
	PartitionScheme, PartitionColumn *Reference
	DataCompressionOptions           []DataCompression
}

// ForeignKey is an element of type SqlForeignKeyConstraint.
type ForeignKey struct {
	*Element
	DefiningTable                  Reference   `dac:"required"`
	Columns                        []Reference `dac:"required"`
	ForeignTable                   Reference   `dac:"required"`
	ForeignColumns                 []Reference `dac:"required"`
	OnDeleteAction, OnUpdateAction ForeignKeyAction
	IsDisabled                     bool
	IsNotForReplication            bool
}

// CheckConstraint is an element of type SqlCheckConstraint.
type CheckConstraint struct {
	*Element
	DefiningTable                   Reference `dac:"required"`
	CheckExpressionScript           Script    `dac:"required"`
	CheckExpressionDependencies     []Entry
	IsDisabled, IsNotForReplication bool
}

// DefaultConstraint is an element of type SqlDefaultConstraint.
type DefaultConstraint struct {
	*Element
	DefiningTable           Reference `dac:"required"`
	ForColumn               Reference `dac:"required"`
	DefaultExpressionScript Script    `dac:"required"`
	ExpressionDependencies  []Entry
}

// EdgeConstraint is an element of type SqlEdgeConstraint.
type EdgeConstraint struct {
	*Element
	DefiningTable  Reference              `dac:"required"`
	Clauses        []EdgeConstraintClause `dac:"required"`
	OnDeleteAction ForeignKeyAction
	IsDisabled     bool
}

// EdgeConstraintClause is an element of type SqlEdgeConstraintClause.
type EdgeConstraintClause struct {
	*Element
	FromTable Reference `dac:"required"`
	ToTable   Reference `dac:"required"`
}

// TableIndex is an element of type SqlIndex, on a table or a view.
type TableIndex struct {
	*Element
	IndexedObject                    Reference       `dac:"required"`
	ColumnSpecifications             []IndexedColumn `dac:"required"`
	IncludedColumns                  []Reference
	FilterPredicate                  Script
	BodyDependencies                 []Entry
	IsUnique, IsClustered            bool
	FillFactor                       int
	IsPadded                         bool
	DoIgnoreDuplicateKey             bool
	DoAllowRowLocks                  bool `dac:"default=True"`
	DoAllowPageLocks                 bool `dac:"default=True"`
	DoRecomputeStatistics            bool `dac:"default=True"`
	DoOptimizeForSequentialKey       bool
	IsDisabled                       bool
	IsHash                           bool
	BucketCount                      int
	Filegroup                        *Reference
	PartitionScheme, PartitionColumn *Reference
	DataCompressionOptions           []DataCompression
}

// IndexedColumn is a key column of an index or a constraint, an element of type
// SqlIndexedColumnSpecification or SqlTableTypeIndexedColumnSpecification.
type IndexedColumn struct {
	*Element
	Column      Reference `dac:"required"`
	IsAscending bool      `dac:"default=True"`
}

// ColumnStoreIndex is an element of type SqlColumnStoreIndex. A clustered one
// lists the table's columns too.
type ColumnStoreIndex struct {
	*Element
	IndexedObject                    Reference `dac:"required"`
	ColumnSpecifications             []IndexedColumn
	IsClustered                      bool
	FilterPredicate                  Script
	BodyDependencies                 []Entry
	CompressionDelay                 int
	IsDisabled                       bool
	Filegroup                        *Reference
	PartitionScheme, PartitionColumn *Reference
	DataCompressionOptions           []DataCompression
}

// XMLIndex is an element of type SqlXmlIndex.
type XMLIndex struct {
	*Element
	IndexedObject        Reference `dac:"required"`
	Column               Reference `dac:"required"`
	IsPrimary            bool
	UsingPrimaryXmlIndex *Reference
	PrimaryXmlIndexUsage SecondaryXMLIndex
}

// SelectiveXMLIndex is an element of type SqlSelectiveXmlIndex.
type SelectiveXMLIndex struct {
	*Element
	IndexedObject                 Reference `dac:"required"`
	Column                        Reference `dac:"required"`
	IsPrimary                     bool
	PromotedPaths                 []*Element // PromotedSQLPath or PromotedXQueryPath
	UsingPrimarySelectiveXmlIndex *Reference
	ForPrimaryPromotedPath        *Reference
}

// PromotedSQLPath is an element of type SqlPromotedNodePathForSqlType.
type PromotedSQLPath struct {
	*Element
	NodePath string   `dac:"required"`
	Type     DataType `dac:"required"`
}

// PromotedXQueryPath is an element of type SqlPromotedNodePathForXQueryType.
type PromotedXQueryPath struct {
	*Element
	NodePath    string `dac:"required"`
	Type        string
	IsSingleton bool
}

// SpatialIndex is an element of type SqlSpatialIndex. The bounding box is of a
// geometry column only.
type SpatialIndex struct {
	*Element
	IndexedObject          Reference `dac:"required"`
	Column                 Reference `dac:"required"`
	Tessellation           Tessellation
	XMin, YMin, XMax, YMax Number
	GridDensityLevel1      GridDensity `dac:"default=2"`
	GridDensityLevel2      GridDensity `dac:"default=2"`
	GridDensityLevel3      GridDensity `dac:"default=2"`
	GridDensityLevel4      GridDensity `dac:"default=2"`
	CellsPerObject         int         // 0: the server's default for the scheme
}

// DataCompression is an element of type SqlDataCompressionOption.
type DataCompression struct {
	*Element
	PartitionNumber  int `dac:"required"`
	CompressionLevel CompressionLevel
}

// Statistic is an element of type SqlStatistic.
type Statistic struct {
	*Element
	Subject                Reference   `dac:"required"`
	Columns                []Reference `dac:"required"`
	FilterPredicate        Script
	ExpressionDependencies []Entry
	NoRecompute            bool
}

// PartitionFunction is an element of type SqlPartitionFunction.
type PartitionFunction struct {
	*Element
	ParameterType  DataType       `dac:"required"`
	Range          PartitionRange `dac:"default=1"`
	BoundaryValues []PartitionValue
}

// PartitionValue is an element of type SqlPartitionValue.
type PartitionValue struct {
	*Element
	ExpressionScript Script `dac:"required"`
}

// PartitionScheme is an element of type SqlPartitionScheme.
type PartitionScheme struct {
	*Element
	PartitionFunction Reference            `dac:"required"`
	Filegroups        []FilegroupSpecifier `dac:"required"`
}

// FilegroupSpecifier is an element of type SqlFilegroupSpecifier.
type FilegroupSpecifier struct {
	*Element
	Filegroup Reference `dac:"required"`
}

// Filegroup is an element of type SqlFilegroup.
type Filegroup struct {
	*Element
	ContainsMemoryOptimizedData bool
}

// FullTextCatalog is an element of type SqlFullTextCatalog.
type FullTextCatalog struct {
	*Element
	Authorizer        *Reference
	IsAccentSensitive bool `dac:"default=True"`
	IsDefault         bool
}

// FullTextIndex is an element of type SqlFullTextIndex. It has the name of its
// table.
type FullTextIndex struct {
	*Element
	IndexedObject        Reference             `dac:"required"`
	KeyName              Reference             `dac:"required"`
	Columns              []FullTextIndexColumn `dac:"required"`
	Catalog              *Reference
	StopList             *Reference
	DoUseSystemStopList  bool `dac:"default=True"`
	ChangeTrackingOption int  // 0 when left out; 2 is MANUAL
}

// FullTextIndexColumn is an element of type SqlFullTextIndexColumnSpecifier.
type FullTextIndexColumn struct {
	*Element
	Column     Reference `dac:"required"`
	TypeColumn *Reference
	LanguageId *int // nil: the server's default
}

// FullTextStopList is an element of type SqlFullTextStopList.
type FullTextStopList struct {
	*Element
	Authorizer *Reference
}

// SearchPropertyList is an element of type SqlSearchPropertyList.
type SearchPropertyList struct {
	*Element
	Authorizer *Reference
}

// SearchProperty is an element of type SqlSearchProperty.
type SearchProperty struct {
	*Element
	SearchPropertyList Reference `dac:"required"`
	PropertySetGuid    string    `dac:"required"`
	Identifier         int       `dac:"required"`
	Description        string
}
