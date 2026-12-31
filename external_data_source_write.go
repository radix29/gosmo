package gosmo

import (
	"context"
	"fmt"
	"strings"
)

// CreateExternalDataSourceRequest describes an external data source to create.
type CreateExternalDataSourceRequest struct {
	Name string

	// Location is the source's URL (https://, abfss://, sqlserver://, …).
	// CREATE EXTERNAL DATA SOURCE requires it.
	Location string

	// Type is the TYPE keyword (HADOOP, BLOB_STORAGE, RDBMS,
	// SHARD_MAP_MANAGER); empty omits it, which SQL Server 2022 and Fabric
	// read off the Location's prefix.
	Type string

	// Credential names a database scoped credential; empty omits it.
	Credential string
}

// createStatement builds CREATE EXTERNAL DATA SOURCE, validating the spec.
func (spec CreateExternalDataSourceRequest) createStatement() (string, error) {
	if strings.TrimSpace(spec.Name) == "" {
		return "", invalidf("external data source has no name")
	}
	if spec.Location == "" {
		return "", invalidf("external data source %q has no location", spec.Name)
	}
	var with []string
	if spec.Type != "" {
		// A keyword, not a literal: only a word goes into the statement.
		if strings.IndexFunc(spec.Type, func(r rune) bool { return r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') }) >= 0 {
			return "", invalidf("external data source %q has an invalid type %q", spec.Name, spec.Type)
		}
		with = append(with, "TYPE = "+strings.ToUpper(spec.Type))
	}
	with = append(with, "LOCATION = "+QuoteLiteral(spec.Location))
	if spec.Credential != "" {
		with = append(with, "CREDENTIAL = "+QuoteName(spec.Credential))
	}
	return fmt.Sprintf("CREATE EXTERNAL DATA SOURCE %s WITH (%s)", QuoteName(spec.Name), strings.Join(with, ", ")), nil
}

// CreateExternalDataSource creates an external data source.
func (d *Database) CreateExternalDataSource(ctx context.Context, spec CreateExternalDataSourceRequest) (*ExternalDataSource, error) {
	stmt, err := spec.createStatement()
	if err != nil {
		return nil, fmt.Errorf("gosmo: create external data source: %w", err)
	}
	if _, err := d.exec(ctx, stmt); err != nil {
		return nil, fmt.Errorf("gosmo: create external data source %q in %q: %w", spec.Name, d.Name, err)
	}
	return createdByName(ctx, d.ExternalDataSourceRef(spec.Name), d.ExternalDataSourceByName, spec.Name)
}
