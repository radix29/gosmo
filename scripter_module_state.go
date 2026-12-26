package gosmo

import (
	"context"
	"fmt"
	"strings"

	"github.com/radix29/gosmo/tsql"
)

// moduleState renders what a module loses when its script runs and its
// definition does not carry: a procedure's startup flag, restated, and the
// module's signatures, which a comment names (signatureNote).
//
// Probed 2026-12-26 on 13 and 17, identical: DROP loses both; ALTER keeps the
// startup flag and drops every signature and countersignature. A view cannot
// be signed (Msg 15560), so nothing is read for one. The error is bare; the
// caller names the module.
func (sc *Scripter) moduleState(ctx context.Context, k moduleKind, schema, name string, objectID int) (string, error) {
	if k.keyword == "VIEW" || sc.db.server.IsFabricDW() {
		return "", nil
	}
	var sb strings.Builder
	// Only a procedure in master can run at startup (Msg 15398).
	if k.keyword == "PROCEDURE" && strings.EqualFold(sc.db.Name, "master") && sc.opts.verb() != ScriptAlter {
		var startup bool
		err := sc.db.queryRowScan(ctx, `SELECT is_auto_executed FROM sys.procedures WHERE object_id = @p1`, []any{objectID}, &startup)
		if err != nil {
			return "", fmt.Errorf("read startup flag: %w", err)
		}
		if startup {
			fmt.Fprintf(&sb, "EXEC sys.sp_procoption @ProcName = %s, @OptionName = 'startup', @OptionValue = 'on';\nGO\n",
				QuoteLiteral(qualifiedName(schema, name)))
		}
	}
	signatures, err := sc.db.moduleSignatures(ctx, `
  AND  cp.major_id = @p1`, objectID)
	if err != nil {
		return "", fmt.Errorf("read signatures: %w", err)
	}
	sb.WriteString(signatureNote(schema, name, signatures))
	return sb.String(), nil
}

// signatureNote is a comment saying that the script leaves the module
// unsigned, with the statement that puts each signature back; "" for a module
// with none. The statements are not the script's to run: signing needs the
// signer's private key, which may want a password or be gone from the server.
//
// It ends its own batch, so that it never becomes part of a definition that a
// caller writes after it.
func signatureNote(schema, name string, signatures []*ModuleSignature) string {
	if len(signatures) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "-- WARNING: %s is signed, and this script leaves it unsigned. Signing it\n"+
		"-- again needs the private key of each signer:\n", tsql.CommentSafe(qualifiedName(schema, name)))
	for _, s := range signatures {
		kind := PlainSignature
		if s.Counter {
			kind = CounterSignature
		}
		line, err := signatureStatement(true, schema, name, Signer{Kind: s.Kind, Name: s.Signer}, kind)
		if err != nil {
			// The signer is hidden from this login, or of a kind gosmo does
			// not know: say what the catalog does.
			line = fmt.Sprintf("%s, by a signer this login cannot see (thumbprint 0x%X)", s.CryptTypeDesc, s.Thumbprint)
		} else {
			line += ";"
		}
		fmt.Fprintf(&sb, "--   %s\n", tsql.CommentSafe(line))
	}
	sb.WriteString("GO\n")
	return sb.String()
}
