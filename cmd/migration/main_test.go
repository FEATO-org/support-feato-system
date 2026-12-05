package main

import "testing"

func TestParsePlan(t *testing.T) {
	tests := []struct {
		name, input string
		want int
		ok bool
	}{
		{"empty", "-- Nothing is modified --\n", 0, true},
		{"create", "-- dry run --\nCREATE TABLE accounts (id BIGINT PRIMARY KEY, state VARCHAR(20) DEFAULT 'open', CHECK (id > 0)) ENGINE=InnoDB;\n", 1, true},
		{"add", "-- dry run --\nALTER TABLE accounts ADD COLUMN state VARCHAR(20) NOT NULL DEFAULT 'open';\nALTER TABLE accounts ADD INDEX ix_state(state);", 2, true},
		{"drop", "-- dry run --\nDROP TABLE accounts;", 0, false},
		{"drop column", "-- dry run --\nALTER TABLE accounts DROP COLUMN state;", 0, false},
		{"skipped", "-- dry run --\n-- Skipped: DROP TABLE accounts;", 0, false},
		{"modify", "-- dry run --\nALTER TABLE accounts MODIFY COLUMN state VARCHAR(1);", 0, false},
		{"compound", "-- dry run --\nALTER TABLE accounts ADD COLUMN a INT, DROP COLUMN state;", 0, false},
		{"rename", "-- dry run --\nALTER TABLE accounts ADD COLUMN a INT, RENAME TO a;", 0, false},
		{"create select", "-- dry run --\nCREATE TABLE accounts (id INT) AS SELECT id FROM old;", 0, false},
		{"comment", "-- dry run --\nALTER TABLE accounts ADD COLUMN a INT /* hidden */;", 0, false},
		{"no footer", "-- dry run --\nCREATE TABLE accounts (id INT)", 0, false},
		{"unexpected", "unknown", 0, false},
		{"unknown clause", "-- dry run --\nALTER TABLE accounts ADD CONSTRAINT c CHECK (id > 0);", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name,func(t *testing.T){
			_, statements, err := parsePlan(tt.input)
			if (err == nil) != tt.ok || len(statements) != tt.want {
				t.Fatalf("statements=%d err=%v",len(statements),err)
			}
		})
	}
}

func TestPlanHashBindsTarget(t *testing.T) {
	a := target{Address:"db:3306",Server:"db",ServerID:1,Database:"sfs",Revision:"abc",SchemaHash:"one",ToolVersion:"v0.17.11"}
	h := planHash(a,"CREATE TABLE a (id INT);")
	b := a
	b.ServerID = 2
	if h == planHash(b,"CREATE TABLE a (id INT);") { t.Fatal("server identity not bound") }
	b = a
	b.SchemaHash = "two"
	if h == planHash(b,"CREATE TABLE a (id INT);") { t.Fatal("schema not bound") }
	if h == planHash(a,"CREATE TABLE b (id INT);") { t.Fatal("SQL not bound") }
}
