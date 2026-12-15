package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRacingStageSelection(t *testing.T) {
	legacy := racingSchemaState{tables:1,legacyIndex:1,legacyNamed:3,stake:oldStake,odds:oldOdds}
	prepared := legacy
	prepared.columns, prepared.selectionIndex = 5, 1
	intermediate := racingSchemaState{tables:1,columns:5,required:5,selectionIndex:1,salesTable:1,stake:oldStake,odds:newOdds,kinds:v3Kinds}
	final := intermediate
	final.stake, final.salesColumns, final.salesRequired, final.approvals = newStake, 2, 2, 1
	v3 := final
	final.kinds = trifectaKinds
	partial := final
	final.trifecta = 1
	drift := final
	drift.kinds = v3Kinds
	unknown := final
	unknown.stake = "unexpected"
	for _, tt := range []struct{
		name string
		state racingSchemaState
		want []string
		fail bool
	}{
		{"empty",racingSchemaState{},nil,false},
		{"legacy",legacy,[]string{prepareStage,finalizeStage,contractStage,trifectaStage},false},
		{"prepared",prepared,[]string{prepareStage,finalizeStage,contractStage,trifectaStage},false},
		{"intermediate",intermediate,[]string{contractStage,trifectaStage},false},
		{"v3",v3,[]string{trifectaStage},false},
		{"partial",partial,[]string{trifectaStage},false},
		{"drift",drift,nil,true},
		{"final",final,nil,false},
		{"unknown",unknown,nil,true},
	} {
		t.Run(tt.name,func(t *testing.T){
			got,err := tt.state.stages()
			if (err != nil) != tt.fail || !reflect.DeepEqual(got,tt.want) { t.Fatalf("stages=%v error=%v",got,err) }
		})
	}
	if normalizeCheck("stake BETWEEN 10 AND 1000 AND stake % 10 = 0") != newStake ||
		normalizeCheck("stake between 10 and 1000 and stake MOD 10 = 0") != newStake {
		t.Fatal("CHECK spelling not normalized")
	}
}

func TestPackagedStageScripts(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("../../db/migrations", trifectaStage))
	if err != nil { t.Fatal(err) }
	alter, err := splitStageSQL(string(body))
	if err != nil || len(alter) != 2 || !strings.HasPrefix(alter[0], "ALTER TABLE racing_tickets\n") ||
		!strings.HasPrefix(alter[1], "ALTER TABLE racing_standard_sales\n") || !strings.Contains(alter[1], "DEFAULT FALSE") {
		t.Fatalf("三連単の段階移行: %v %v", alter, err)
	}
	for _, name := range []string{prepareStage,finalizeStage,contractStage} {
		body,err := os.ReadFile(filepath.Join("../../db/migrations",name))
		if err != nil { t.Fatal(err) }
		statements,err := splitStageSQL(string(body))
		if err != nil { t.Fatal(err) }
		var procedure,call,drop bool
		for _, s := range statements {
			if strings.HasPrefix(s,"CREATE OR REPLACE PROCEDURE ") {
				procedure = strings.HasSuffix(s,"END") && strings.Contains(s,"SIGNAL SQLSTATE")
			}
			if strings.HasPrefix(s,"CALL ") { call = true }
			if strings.HasPrefix(s,"DROP PROCEDURE ") { drop = true }
			if strings.Contains(s,"DELIMITER ") { t.Fatal("client directive sent to server") }
		}
		if !procedure || !call || !drop { t.Fatalf("incomplete procedure in %s",name) }
	}
}

func TestStagedPlanApproval(t *testing.T) {
	state := racingSchemaState{tables:1}
	a := []racingStage{{prepareStage,"SELECT 1;"}}
	b := []racingStage{{prepareStage,"SELECT 2;"}}
	p := stagedPlanText(state,a,"-- Nothing is modified --")
	if strings.Contains(p,"-- Nothing is modified --") { t.Fatal("stage plan would be skipped by infrastructure") }
	if planHash(target{},p) == planHash(target{},stagedPlanText(state,b,"-- Nothing is modified --")) { t.Fatal("script content not approved") }
	if planHash(target{},p) == planHash(target{},stagedPlanText(racingSchemaState{tables:1,columns:1},a,"-- Nothing is modified --")) { t.Fatal("stage state not approved") }
	original := "ALTER TABLE a ADD COLUMN a INT;\nCREATE TABLE b (s VARCHAR(20) DEFAULT 'a;b');\nALTER TABLE c ADD COLUMN d INT;"
	if !residualApproved(original,"CREATE TABLE b (s VARCHAR(20) DEFAULT 'a;b');\nALTER TABLE c ADD COLUMN d INT;") { t.Fatal("unchanged residual rejected") }
	if residualApproved(original,"ALTER TABLE c DROP COLUMN d;") || residualApproved(original,"ALTER TABLE c ADD COLUMN d INT;\nALTER TABLE a ADD COLUMN a INT;") { t.Fatal("unapproved residual accepted") }
	if _,err := splitStageSQL("DELIMITER //\nSELECT 1;\n"); err == nil { t.Fatal("incomplete stage accepted") }
}
