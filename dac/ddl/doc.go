// Package ddl writes the T-SQL that creates the objects of a [model.Model].
//
// A [Generator] takes one element at a time and gives the batches that make it.
// It does not order them: a table comes before its indexes, a type before the
// table that uses it. It refuses what it cannot write in full, an attribute of a
// known object as much as an unknown object, with an [ErrUnsupported].
//
// It needs no server.
package ddl
