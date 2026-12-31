package ddl

import (
	"fmt"
	"strings"

	"github.com/radix29/gosmo/dac/model"
)

// plainTypes are the server's types without arguments. A type that is not known
// is refused: what it needs beside its name is not known either.
var plainTypes = map[string]bool{
	"bigint": true, "bit": true, "date": true, "datetime": true, "geography": true, "geometry": true,
	"hierarchyid": true, "image": true, "int": true, "money": true, "ntext": true, "real": true, "rowversion": true,
	"smalldatetime": true, "smallint": true, "smallmoney": true, "sql_variant": true, "sysname": true, "text": true,
	"timestamp": true, "tinyint": true, "uniqueidentifier": true,
}

// typeName is the name of a type of the server, in lower case, without the schema
// that some have in a package; empty for any other type.
func typeName(r model.Reference) string {
	if r.External != "BuiltIns" {
		return ""
	}
	p, err := model.SplitName(r.Name)
	if err != nil || len(p) > 2 || len(p) == 2 && p[0] != "sys" {
		return ""
	}
	return strings.ToLower(p[len(p)-1])
}

// dataType is the declaration of a type. Only what the type has is looked at:
// Extract writes date with IsMax.
func (b *builder) dataType(t model.DataType) string {
	if t.Type.External == "" {
		return b.name(t.Type.Name, 2)
	}
	name := typeName(t.Type)
	switch name {
	case "char", "nchar", "binary", "varchar", "nvarchar", "varbinary":
		switch {
		case t.IsMax:
			return name + "(max)"
		case t.Length > 0:
			return fmt.Sprintf("%s(%d)", name, t.Length)
		}
	case "decimal", "numeric":
		if t.Precision > 0 {
			return fmt.Sprintf("%s(%d, %d)", name, t.Precision, t.Scale)
		}
	case "float":
		if t.Precision > 0 {
			return fmt.Sprintf("float(%d)", t.Precision)
		}
	case "datetime2", "datetimeoffset", "time":
		return fmt.Sprintf("%s(%d)", name, t.Scale)
	case "vector":
		b.since(17, "2025", "the type vector")
		return fmt.Sprintf("vector(%d)", t.Dimension)
	case "json":
		b.since(17, "2025", "the type json")
	case "xml":
		if c := t.XmlSchemaCollection; c != nil {
			style := "CONTENT"
			if t.XmlStyle != 0 {
				style = keyword(b, "XML style", t.XmlStyle, map[model.XMLStyle]string{model.XMLContent: "CONTENT", model.XMLDocument: "DOCUMENT"})
			}
			return "xml(" + style + " " + b.name(c.Name, 2) + ")"
		}
	default:
		if !plainTypes[name] {
			b.unsupported("the type %s", t.Type)
		}
	}
	return name
}

// isLOB tells a type whose values TEXTIMAGE_ON places.
func (b *builder) isLOB(t model.DataType) bool {
	if t.Type.External == "" {
		e := b.find(t.Type, "SqlUserDefinedDataType")
		return e != nil && isTrue(e, "IsMax")
	}
	switch typeName(t.Type) {
	case "varchar", "nvarchar", "varbinary":
		return t.IsMax
	case "text", "ntext", "image", "xml", "json", "geometry", "geography":
		return true
	}
	return false
}

func (b *builder) aliasType(t model.AliasType) {
	base := b.dataType(model.DataType{Type: t.Type, Length: t.Length, IsMax: t.IsMax, Precision: t.Precision, Scale: t.Scale})
	b.add(fmt.Sprintf("CREATE TYPE %s FROM %s %s;", b.name(t.Name, 2), base, nullable(t.IsNullable)))
}

func nullable(is bool) string {
	if is {
		return "NULL"
	}
	return "NOT NULL"
}

// tableType writes the constraints with the columns: a type cannot be altered.
func (b *builder) tableType(t model.TableType) {
	if t.IsMemoryOptimized {
		b.unsupported("a memory-optimized table type")
	}
	var parts []string
	var scripts []model.Script
	defaults := map[string]model.Script{} // by column
	var constraints []string
	for _, e := range t.Constraints {
		switch e.Type {
		case "SqlTableTypeDefaultConstraint":
			if d, ok := view[model.TableTypeDefault](b, e); ok {
				defaults[d.ForColumn.Name] = d.DefaultExpressionScript
				scripts = append(scripts, d.DefaultExpressionScript)
			}
		case "SqlTableTypePrimaryKeyConstraint":
			if k, ok := view[model.TableTypePrimaryKey](b, e); ok {
				constraints = append(constraints, b.typeKey("PRIMARY KEY", k.IsClustered, k.DoIgnoreDuplicateKey, k.ColumnSpecifications))
			}
		case "SqlTableTypeUniqueConstraint":
			if k, ok := view[model.TableTypeUnique](b, e); ok {
				constraints = append(constraints, b.typeKey("UNIQUE", k.IsClustered, k.DoIgnoreDuplicateKey, k.ColumnSpecifications))
			}
		case "SqlTableTypeCheckConstraint":
			if c, ok := view[model.TableTypeCheck](b, e); ok {
				constraints = append(constraints, "CHECK ("+b.expression(c.CheckExpressionScript)+")")
				scripts = append(scripts, c.CheckExpressionScript)
			}
		default:
			b.unsupported("a part of type %s", e.Type)
		}
	}
	for _, e := range t.Columns {
		switch e.Type {
		case "SqlTableTypeSimpleColumn":
			c, ok := view[model.TableTypeColumn](b, e)
			if !ok {
				continue
			}
			s := b.quotedLast(c.Name) + " " + b.dataType(c.TypeSpecifier) + b.collate(c.Collation)
			if d, ok := defaults[c.Name]; ok {
				s += " DEFAULT " + b.expression(d)
				delete(defaults, c.Name)
			}
			if c.IsIdentity {
				s += fmt.Sprintf(" IDENTITY(%s, %s)", c.IdentitySeed, c.IdentityIncrement)
			}
			if c.IsRowGuidColumn {
				s += " ROWGUIDCOL"
			}
			parts = append(parts, s+" "+nullable(c.IsNullable))
		case "SqlTableTypeComputedColumn":
			if c, ok := view[model.TableTypeComputedColumn](b, e); ok {
				parts = append(parts, b.computed(c.Name, c.ExpressionScript, c.IsPersisted, c.IsPersistedNullable))
				scripts = append(scripts, c.ExpressionScript)
			}
		default:
			b.unsupported("a part of type %s", e.Type)
		}
	}
	for column := range defaults {
		b.invalid("a default for %s, which is not one of its columns", column)
	}
	parts = append(parts, constraints...)
	for _, x := range t.Indexes {
		unique := ""
		if x.IsUnique {
			unique = " UNIQUE"
		}
		parts = append(parts, "INDEX "+b.quotedLast(x.Name)+unique+" ("+b.keyColumns(x.ColumnSpecifications)+")")
	}
	b.add("CREATE TYPE "+b.name(t.Name, 2)+" AS TABLE (\n\t"+strings.Join(parts, ",\n\t")+"\n);", scripts...)
}

func (b *builder) typeKey(kind string, isClustered, ignoreDuplicates bool, cols []model.IndexedColumn) string {
	s := kind + " " + clustered(isClustered) + " (" + b.keyColumns(cols) + ")"
	if ignoreDuplicates {
		s += " WITH (IGNORE_DUP_KEY = ON)"
	}
	return s
}

func clustered(is bool) string {
	if is {
		return "CLUSTERED"
	}
	return "NONCLUSTERED"
}
