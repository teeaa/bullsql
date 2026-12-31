package db

import (
	"strings"
	"testing"
)

func TestFormatQuery(t *testing.T) {
	for _, tc := range []struct{ engine, in, want string }{
		{Postgres, "select * from foo;", "select\n  *\nfrom\n  foo;"},
		{MySQL, "select `a b` from t; select 2", "select\n  `a b`\nfrom\n  t;\n\nselect\n  2"},
		{SQLServer, "select [go] from t", "select\n  [go]\nfrom\n  t"},
		{Dynamo, `insert into "Music" value {'Tags':<<'a','b'>>}`, "insert into\n  \"Music\"\nvalue\n  {'Tags':<<'a',\n  'b'>>}"},
		{Postgres, "select a, count(*) from t join u on t.id=u.id left join v using (id) where a between 1 and 2 and b in (1,2) group by a order by a desc limit 10",
			"select\n  a,\n  count(*)\nfrom\n  t\n  join u on t.id = u.id\n  left join v using (id)\nwhere\n  a between 1 and 2\n  and b in (1, 2)\ngroup by\n  a\norder by\n  a desc\nlimit\n  10"},
		{Postgres, "with x as (select 1 as a) select * from x union all select a from y",
			"with\n  x as (\n    select\n      1 as a\n  )\nselect\n  *\nfrom\n  x\nunion all\nselect\n  a\nfrom\n  y"},
		{Postgres, "insert into t (a, b) values (1, 'x'), (2, 'y')", "insert into\n  t (a, b)\nvalues\n  (1, 'x'),\n  (2, 'y')"},
		{Postgres, "update t set a = 1, b = now() where id = 5", "update t\nset\n  a = 1,\n  b = now()\nwhere\n  id = 5"},
		{Postgres, "delete from t where id = 5", "delete from t\nwhere\n  id = 5"},
		{Postgres, "select case when a then 1 else 2 end as n from t", "select\n  case\n    when a then 1\n    else 2\n  end as n\nfrom\n  t"},
		{Postgres, "create table t (id bigint primary key, name varchar(255) not null, foreign key (u) references u (id) on delete set null)",
			"create table t (\n  id bigint primary key,\n  name varchar(255) not null,\n  foreign key (u) references u (id) on delete set null\n)"},
		{Postgres, "-- hello\nselect 1, -- one\n2; -- done\nselect 3", "-- hello\nselect\n  1, -- one\n  2; -- done\n\nselect\n  3"},
		{Postgres, "select a->>'k', x::int, -1, 'it''s' from t", "select\n  a->>'k',\n  x::int,\n  -1,\n  'it''s'\nfrom\n  t"},
		{Postgres, "select 'a'\n'b'", "select\n  'a'\n  'b'"}, // on one line this would be a mistake
		{Postgres, "select /* a /* b */ select ( from ' */ 1 from t", "select\n  /* a /* b */ select ( from ' */ 1\nfrom\n  t"},
		{SQLServer, "select /* a /* b */ from */ 1", "select\n  /* a /* b */ from */ 1"},
		{MySQL, "select /* a /* b */ 1 from t", "select\n  /* a /* b */ 1\nfrom\n  t"}, // MySQL does not nest them
		{MySQL, "select 5--3 from t -- a", "select\n  5--3\nfrom\n  t -- a"},
		{MySQL, "select 5 # a\nfrom t", "select\n  5 # a\nfrom\n  t"},
		{Postgres, "grant select, insert on t to u", "grant select,\ninsert on t to u"},
	} {
		got, err := FormatQuery(tc.engine, tc.in)
		if err != nil || got != tc.want {
			t.Errorf("%s\ngot  %q %v\nwant %q", tc.in, got, err, tc.want)
			continue
		}
		if again, err := FormatQuery(tc.engine, got); err != nil || again != got {
			t.Errorf("%s: formatting it again gives %q %v", tc.in, again, err)
		}
	}
}

func TestFormatCase(t *testing.T) {
	for _, tc := range []struct{ engine, in, want string }{
		{Postgres, "select a -- from here\n, 'select', \"order\",  t.order\n\nfrom t   order  by Name;\n", "SELECT a -- from here\n, 'select', \"order\",  t.order\n\nFROM t   ORDER  BY Name;\n"},
		{MySQL, "delimiter ;;\nselect 1;;", "delimiter ;;\nSELECT 1;;"},
		{Dynamo, "select email, data from \"shop-users\" where age > 3 and country = 'or' or name is not null", "SELECT email, data FROM \"shop-users\" WHERE age > 3 AND country = 'or' OR name IS NOT NULL"},
		{Dynamo, "case when a then b else c end", "CASE WHEN a THEN b ELSE c END"},
		{MySQL, "case when a then b else c end", "CASE WHEN a THEN b ELSE c END"},
		{SQLServer, "case when a then b else c end", "CASE WHEN a THEN b ELSE c END"},
		{SQLServer, "select top 5 percent a from t except select b from u", "SELECT TOP 5 PERCENT a FROM t EXCEPT SELECT b FROM u"},
		{SQLServer, "string_agg(a, ',') within group (order by a)", "string_agg(a, ',') WITHIN GROUP (ORDER BY a)"},
	} {
		if got, err := FormatCase(tc.engine, tc.in); err != nil || got != tc.want {
			t.Errorf("got %q %v, want %q", got, err, tc.want)
		}
	}
}

func TestFormatRefuses(t *testing.T) {
	for _, tc := range []struct{ engine, in, want string }{
		{Redis, "get user", "Only SQL"},
		{Postgres, "select (((", "was not changed"},
		{Postgres, "select 'a", "was not changed"},
		{Postgres, "select 1 /* a", "was not changed"},
		{Postgres, "select 1 /*/", "was not changed"},
		{Postgres, "do $body$ begin  end $body$", "$body$"},
		{MySQL, "select 1;\nDELIMITER ;;\nselect 2;;", "DELIMITER"},
		{SQLServer, "exec p 1\ngo -- next\nexec p 2", "SQL with GO lines"},
	} {
		if got, err := FormatQuery(tc.engine, tc.in); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: got %q %v, want an error with %q", tc.in, got, err, tc.want)
		}
	}
}
