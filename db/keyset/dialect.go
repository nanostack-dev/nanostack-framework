package keyset

import (
	"fmt"

	ijet "github.com/nanostack-dev/nanostack-framework/db/internal/jet"
	"github.com/nanostack-dev/nanostack-framework/db/mysql"
	"github.com/nanostack-dev/nanostack-framework/db/postgres"
	"github.com/nanostack-dev/nanostack-framework/db/sqlite"
)

// dialect is the SQL a page writes. PostgreSQL also serves CockroachDB, and
// MySQL also serves MariaDB.
type dialect uint8

const (
	dialectPostgres dialect = 1 << iota
	dialectMySQL
	dialectSQLite
)

func (d dialect) String() string {
	switch d {
	case dialectPostgres:
		return "PostgreSQL"
	case dialectMySQL:
		return "MySQL"
	case dialectSQLite:
		return "SQLite"
	}
	return fmt.Sprintf("dialect(%d)", uint8(d))
}

// dialects is a set of dialects.
type dialects uint8

func (s dialects) has(d dialect) bool { return s&dialects(d) != 0 }

// pageSource is a resolved Source: the dialect, and the statements a page
// runs in that dialect's builder.
type pageSource interface {
	dialect() dialect
	count(where ijet.BoolExpression) ijet.Statement
	// rows selects columns. offset < 0 writes no OFFSET.
	rows(
		columns []ijet.Projection, where ijet.BoolExpression, orderBy []ijet.OrderByClause, limit, offset int64,
	) ijet.Statement
}

// resolveSource resolves the table or join of a page. The dialect packages
// have no common table interface, so it switches on the three ReadableTable
// types.
func resolveSource(source Source) (pageSource, error) {
	switch table := source.(type) {
	case nil:
		return nil, ErrPageSourceMissing
	case postgres.ReadableTable:
		return postgresSource{table}, nil
	case mysql.ReadableTable:
		return mysqlSource{table}, nil
	case sqlite.ReadableTable:
		return sqliteSource{table}, nil
	default:
		return nil, fmt.Errorf(
			"%w: %T is not a table or join of db/postgres, db/mysql or db/sqlite", ErrDialect, source,
		)
	}
}

// selectStatement is what the SELECT statements of the three dialects have in common.
type selectStatement[S any] interface {
	ijet.Statement
	WHERE(ijet.BoolExpression) S
	ORDER_BY(...ijet.OrderByClause) S
	LIMIT(int64) S
	OFFSET(int64) S
}

func filtered[S selectStatement[S]](stmt S, where ijet.BoolExpression) S {
	if where == nil {
		return stmt
	}
	return stmt.WHERE(where)
}

func paged[S selectStatement[S]](
	stmt S, where ijet.BoolExpression, orderBy []ijet.OrderByClause, limit, offset int64,
) S {
	stmt = filtered(stmt, where)
	if len(orderBy) > 0 {
		stmt = stmt.ORDER_BY(orderBy...)
	}
	stmt = stmt.LIMIT(limit)
	if offset >= 0 {
		stmt = stmt.OFFSET(offset)
	}
	return stmt
}

type postgresSource struct{ table postgres.ReadableTable }

func (postgresSource) dialect() dialect { return dialectPostgres }

func (s postgresSource) count(where ijet.BoolExpression) ijet.Statement {
	return filtered(s.table.SELECT(postgres.COUNT(postgres.STAR)), where)
}

func (s postgresSource) rows(
	columns []ijet.Projection, where ijet.BoolExpression, orderBy []ijet.OrderByClause, limit, offset int64,
) ijet.Statement {
	return paged(s.table.SELECT(columns[0], columns[1:]...), where, orderBy, limit, offset)
}

type mysqlSource struct{ table mysql.ReadableTable }

func (mysqlSource) dialect() dialect { return dialectMySQL }

func (s mysqlSource) count(where ijet.BoolExpression) ijet.Statement {
	return filtered(s.table.SELECT(mysql.COUNT(mysql.STAR)), where)
}

func (s mysqlSource) rows(
	columns []ijet.Projection, where ijet.BoolExpression, orderBy []ijet.OrderByClause, limit, offset int64,
) ijet.Statement {
	return paged(s.table.SELECT(columns[0], columns[1:]...), where, orderBy, limit, offset)
}

type sqliteSource struct{ table sqlite.ReadableTable }

func (sqliteSource) dialect() dialect { return dialectSQLite }

func (s sqliteSource) count(where ijet.BoolExpression) ijet.Statement {
	return filtered(s.table.SELECT(sqlite.COUNT(sqlite.STAR)), where)
}

func (s sqliteSource) rows(
	columns []ijet.Projection, where ijet.BoolExpression, orderBy []ijet.OrderByClause, limit, offset int64,
) ijet.Statement {
	return paged(s.table.SELECT(columns[0], columns[1:]...), where, orderBy, limit, offset)
}
