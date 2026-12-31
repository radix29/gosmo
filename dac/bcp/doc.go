// Package bcp reads and writes the row data of a BACPAC: the TableData-….BCP
// files. The encoding looks like bcp's native format and is not the same.
//
// A file holds rows and nothing else, so it can be read only with the columns of
// its table, in the order of the model: a [Layout]. [Reader] cuts a file into
// values, and [Layout.AppendRow] puts them together again. A [Value] is the bytes
// of the file; [Layout.Decode] and [Layout.Encode] turn it into a Go value and
// back without loss.
//
// Files come from anywhere, so every length and every value is checked against its
// column. A wrong layout is then found too, in most cases within a row or two.
//
// It needs no server and imports only the standard library.
package bcp
