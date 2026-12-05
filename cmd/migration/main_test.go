package main

import "testing"

func TestParsePlan(t *testing.T) {
	tests := []struct {
		name, input, want string
		ok bool
	}{
		{"empty", "-- Nothing is modified --\n", "", true},
		{"create", "-- dry run --\nCREATE TABLE accounts (id INT);", "CREATE TABLE accounts (id INT);", true},
		{"drop", "-- dry run --\nDROP TABLE accounts;", "DROP TABLE accounts;", true},
		{"modify", "-- dry run --\nALTER TABLE accounts MODIFY COLUMN state VARCHAR(1);", "ALTER TABLE accounts MODIFY COLUMN state VARCHAR(1);", true},
		{"compound", "-- dry run --\nALTER TABLE accounts ADD COLUMN a INT, DROP COLUMN state;", "ALTER TABLE accounts ADD COLUMN a INT, DROP COLUMN state;", true},
		{"literal", "-- dry run --\nALTER TABLE accounts ADD COLUMN label VARCHAR(20) DEFAULT 'a;b';\nCREATE INDEX ix ON accounts(label);", "ALTER TABLE accounts ADD COLUMN label VARCHAR(20) DEFAULT 'a;b';\nCREATE INDEX ix ON accounts(label);", true},
		{"skipped", "-- dry run --\n-- Skipped: DROP TABLE accounts;", "", false},
		{"no footer", "-- dry run --\nCREATE TABLE accounts (id INT)", "", false},
		{"unexpected", "unknown", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name,func(t *testing.T){
			_, batch, err := parsePlan(tt.input)
			if (err == nil) != tt.ok || batch != tt.want {
				t.Fatalf("batch=%q err=%v",batch,err)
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

func TestSwarmDatabaseHostname(t *testing.T) {
	if !hostPattern.MatchString("system_mariadb") {
		t.Fatal("Swarm service hostname rejected")
	}
	if hostPattern.MatchString("db:3306") {
		t.Fatal("port must be specified separately")
	}
}
