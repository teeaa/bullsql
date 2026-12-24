import { MSSQL, MySQL, PostgreSQL, SQLDialect, SQLite, type StandardSQL } from "@codemirror/lang-sql";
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
  formatter?: DialectOptions | null; // for formatting queries, if not standard SQL; null if they cannot be formatted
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
  noTransfer?: true; // cannot import or export
  lines?: true; // each line is a command, so suggestions only fit at its start
  query?: (table: string) => string; // reads a table, if not SELECT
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

const redisCommands = SQLDialect.define({
  keywords:
    "append bitcount bitop bitpos blmove blpop brpop bzpopmax bzpopmin client config copy dbsize decr decrby del discard echo eval evalsha exec exists expire expireat expiretime fcall flushall flushdb function geoadd geodist geopos geosearch get getbit getdel getex getrange hdel hexists hget hgetall hincrby hincrbyfloat hkeys hlen hmget hrandfield hscan hset hsetnx hstrlen hvals incr incrby incrbyfloat info keys lastsave latency lindex linsert llen lmove lpop lpos lpush lpushx lrange lrem lset ltrim memory mget move mset msetnx multi object persist pexpire pexpireat pfadd pfcount pfmerge ping psetex pttl publish pubsub randomkey rename renamenx rpop rpush rpushx sadd scan scard script sdiff sdiffstore select set setbit setex setnx setrange sinter sintercard sinterstore sismember slowlog smembers smismember smove sort spop srandmember srem sscan strlen sunion sunionstore time touch ttl type unlink unwatch wait watch xack xadd xautoclaim xclaim xdel xgroup xinfo xlen xpending xrange xread xreadgroup xrevrange xtrim zadd zcard zcount zdiff zincrby zinter zinterstore zlexcount zmscore zpopmax zpopmin zrandmember zrange zrangestore zrank zrem zremrangebylex zremrangebyrank zremrangebyscore zrevrank zscan zscore zunion zunionstore",
  types: " ", // empty would mean those of SQL
  backslashEscapes: true,
  doubleQuotedStrings: true,
  spaceAfterDashes: true,
});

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
  redis: {
    label: "Redis",
    short: "redis",
    form: "server",
    port: 6379,
    schemas: "none",
    home: "Keys",
    dialect: redisCommands,
    formatter: null,
    noTransfer: true,
    lines: true,
    query: (pattern) => `SCAN 0 MATCH ${JSON.stringify(pattern)} COUNT 1000`,
    unpaged: true,
    queryHint: "Write each command on a line of its own.",
  },
};

/** The schema whose tables need no prefix. */
export const homeSchema = (c?: Connection) => engines[c?.engine ?? ""]?.home ?? c?.database ?? "";

export function quoteName(engine: string, name: string) {
  const [open, close] = engines[engine]?.quotes ?? ['"', '"'];
  return open + name.replaceAll(close, close + close) + close;
}
