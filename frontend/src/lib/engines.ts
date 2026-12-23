import { MSSQL, MySQL, PostgreSQL, SQLite, type StandardSQL } from "@codemirror/lang-sql";
import { type DialectOptions, mysql, postgresql, sql, sqlite, transactsql } from "sql-formatter";
import type { Connection } from "@/lib/api";

/** What the app has to know about a database type. See docs/adding-a-database.md. */
export interface Engine {
  label: string;
  short: string; // in the names of connections
  /** Which fields the connection dialog shows: an address and login, a file, or an AWS account. */
  form: "server" | "file" | "aws";
  port: number; // 0 unless the form is "server"
  /** Whether a connection holds named groups of tables, and what they are. */
  schemas: "schemas" | "databases" | "none";
  /** The schema whose tables need no prefix, if it is not the database of the connection. */
  home?: string;
  dialect?: typeof StandardSQL; // for the editor
  formatter?: DialectOptions; // for formatting queries, if not standard SQL
  quotes?: [string, string]; // around names, if not double quotes
  lowersNames?: true; // names without quotes become lower case
  /** The table designer. Leave it out if tables have no fixed structure. */
  designer?: {
    types: string[]; // suggestions
    id: string; // type of the first column of a new table
    text: string; // type of other new columns
    unnamedConstraints?: true; // unique constraints cannot have a name
  };
  json?: true; // imports and exports JSON instead of SQL and CSV
  unpaged?: true; // tables cannot be sorted or read page by page
  queryHint?: string;
  exportHint?: string;
  importHint?: string; // not shown for CSV
}

/** Standard SQL with DynamoDB's lists, maps and sets. */
const partiQL: DialectOptions = {
  ...sql,
  name: "partiql",
  tokenizerOptions: {
    ...sql.tokenizerOptions,
    extraParens: ["[]", "{}"],
    operators: ["||", ":", "<<", ">>"],
    reservedKeywords: [...sql.tokenizerOptions.reservedKeywords, "MISSING", "REMOVE", "RETURNING"],
    reservedFunctionNames: [...sql.tokenizerOptions.reservedFunctionNames, "ATTRIBUTE_TYPE", "BEGINS_WITH", "CONTAINS", "SIZE"],
  },
};

export const engines: Record<string, Engine> = {
  postgres: {
    label: "PostgreSQL",
    short: "psql",
    form: "server",
    port: 5432,
    schemas: "schemas",
    home: "public",
    dialect: PostgreSQL,
    formatter: postgresql,
    lowersNames: true,
    designer: {
      types: ["bigint", "integer", "smallint", "numeric(10,2)", "double precision", "boolean", "text", "varchar(255)", "uuid", "date", "timestamp", "timestamptz", "time", "interval", "jsonb", "bytea", "text[]"],
      id: "bigint",
      text: "varchar(255)",
    },
  },
  mysql: {
    label: "MySQL / MariaDB",
    short: "mysql",
    form: "server",
    port: 3306,
    schemas: "databases",
    dialect: MySQL,
    formatter: mysql,
    quotes: ["`", "`"],
    designer: {
      types: ["bigint", "int", "smallint", "tinyint(1)", "decimal(10,2)", "double", "varchar(255)", "text", "longtext", "char(36)", "date", "datetime", "timestamp", "time", "json", "blob", "enum('a','b')"],
      id: "bigint",
      text: "varchar(255)",
    },
    importHint: "MySQL cannot undo changes to tables. If the file fails partway, the statements before the error stay applied.",
  },
  sqlserver: {
    label: "SQL Server",
    short: "mssql",
    form: "server",
    port: 1433,
    schemas: "schemas",
    home: "dbo",
    dialect: MSSQL,
    formatter: transactsql,
    quotes: ["[", "]"],
    designer: {
      types: ["bigint", "int", "smallint", "tinyint", "bit", "decimal(10,2)", "money", "float", "nvarchar(255)", "nvarchar(max)", "varchar(255)", "uniqueidentifier", "date", "datetime2", "datetimeoffset", "time", "varbinary(max)", "xml"],
      id: "bigint",
      text: "nvarchar(255)",
    },
  },
  sqlite: {
    label: "SQLite",
    short: "sqlite",
    form: "file",
    port: 0,
    schemas: "none",
    home: "main",
    dialect: SQLite,
    formatter: sqlite,
    designer: {
      types: ["INTEGER", "TEXT", "REAL", "NUMERIC", "BLOB", "DATE", "DATETIME", "BOOLEAN"],
      id: "INTEGER",
      text: "TEXT",
      unnamedConstraints: true,
    },
  },
  dynamodb: {
    label: "DynamoDB",
    short: "dynamodb",
    form: "aws",
    port: 0,
    schemas: "none",
    home: "Tables",
    formatter: partiQL,
    json: true,
    unpaged: true,
    queryHint: "Without a key in WHERE, SELECT scans the whole table and uses read capacity.",
    exportHint: "This reads the whole table and uses read capacity.",
    importHint: "Items with the same key as an item in the file will be replaced.",
  },
};

/** The schema whose tables need no prefix. */
export const homeSchema = (c?: Connection) => engines[c?.engine ?? ""]?.home ?? c?.database ?? "";

export function quoteName(engine: string, name: string) {
  const [open, close] = engines[engine]?.quotes ?? ['"', '"'];
  return open + name.replaceAll(close, close + close) + close;
}
