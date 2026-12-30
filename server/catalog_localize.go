package server

import (
	"encoding/json"
	"log"

	"github.com/Autumn-27/artex/agent"
)

// localizeBuiltinCatalog is the one-time migration that rewrites the built-in
// catalog rows that were seeded in Chinese into their English code defaults.
//
// Scope (all preserved-if-edited):
//   - agents.name / description      -> builtinAgents via seedBuiltins (already upserted each boot)
//   - tools.description / schema     -> RefreshToolDefaults (returns 0 rows for user-custom tools)
//   - agent_prompt_vars description  -> seedBuiltins upsert
//   - agent_prompts template_text    -> ResetPromptToDefault (appends a new version, old kept in history)
//   - intercept_rules name/message   -> refreshed from the code default table
//
// Guarded by a settings flag so it runs exactly once per database.
func (s *Server) localizeBuiltinCatalog() {
	const flag = "catalog_english_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	pg := s.m.pg

	// 1) Tools: description + parameter descriptions in schema.
	nTools := 0
	for _, t := range s.orchestrationTools() {
		schema, _ := json.Marshal(t.InputSchema())
		if err := pg.RefreshToolDefaults(t.Name(), t.Description(), schema); err != nil {
			log.Printf("[catalog] refresh orchestration tool %s failed: %v", t.Name(), err)
			continue
		}
		nTools++
	}
	for _, t := range s.platformTools() {
		schema, _ := json.Marshal(t.InputSchema())
		if err := pg.RefreshToolDefaults(t.Name(), t.Description(), schema); err != nil {
			log.Printf("[catalog] refresh platform tool %s failed: %v", t.Name(), err)
			continue
		}
		nTools++
	}
	for _, sd := range agent.BuiltinToolSeeds() {
		schema, _ := json.Marshal(sd.Schema)
		if err := pg.RefreshToolDefaults(sd.Key, sd.Desc, schema); err != nil {
			log.Printf("[catalog] refresh builtin tool %s failed: %v", sd.Key, err)
			continue
		}
		nTools++
	}

	// 2) Agent prompt templates: append the English code default as a new version.
	nPrompts := 0
	for key, tmpl := range agent.BuiltinPromptSeeds() {
		a, err := pg.GetAgentByKey(key)
		if err != nil || a == nil {
			continue
		}
		if cur, err := pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
			continue
		}
		if _, err := pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
			log.Printf("[catalog] refresh prompt %s failed: %v", key, err)
			continue
		}
		nPrompts++
	}
	// The reporter agent has its own prompt constant, seeded outside BuiltinPromptSeeds.
	if a, err := pg.GetAgentByKey("reporter"); err == nil && a != nil {
		if cur, err := pg.CurrentPrompt(a.ID); err == nil && cur != agent.ReporterDefaultPrompt {
			if _, err := pg.ResetPromptToDefault(a.ID, agent.ReporterDefaultPrompt); err == nil {
				nPrompts++
			}
		}
	}

	// 2b) Tool families seeded outside BuiltinToolSeeds: retest, traffic, finding workflow.
	for _, t := range s.findingRetestTools() {
		schema, _ := json.Marshal(t.InputSchema())
		_ = pg.RefreshToolDefaults(t.Name(), t.Description(), schema)
		nTools++
	}
	if t := s.toolGetFindingTraffic(); t != nil {
		schema, _ := json.Marshal(t.InputSchema())
		_ = pg.RefreshToolDefaults(t.Name(), t.Description(), schema)
		nTools++
	}
	if t := s.toolBindFindingTraffic(); t != nil {
		schema, _ := json.Marshal(t.InputSchema())
		_ = pg.RefreshToolDefaults(t.Name(), t.Description(), schema)
		nTools++
	}

	// 2c) Traffic tools (seeded via wireTools from the traffic package).
	if s.m.traffic != nil {
		for _, t := range s.m.traffic.Tools() {
			schema, _ := json.Marshal(t.InputSchema())
			_ = pg.RefreshToolDefaults(t.Name(), t.Description(), schema)
			nTools++
		}
	}

	// 3) Built-in intercept rules: the code defaults are the English source of truth.
	//    Match by rule name so a user-added rule is never touched.
	nRules := pg.RefreshBuiltinInterceptRuleTexts()

	// 3b) Reporter / retester agent title + description (seeded in Chinese before).
	tx, err := pg.Begin()
	if err == nil {
		_, _ = tx.Exec(`UPDATE agents SET name=$2, description=$3 WHERE key=$1 AND builtin=false AND name LIKE '%报告%'`,
			"reporter", "Report writing",
			"Detailed vulnerability report writing: automatically triggered when a vulnerability is found; after gathering evidence and the execution process, write a Markdown report and write it back.")
		_, _ = tx.Exec(`UPDATE agents SET name=$2, description=$3 WHERE key=$1 AND builtin=false AND name LIKE '%复测%'`,
			"retester", "Vulnerability retest",
			"Manually started from vulnerability details; reads the original evidence and saves an independent retest conclusion.")
		_ = tx.Commit()
	}

	log.Printf("[catalog] localised built-in catalog: tools=%d prompts=%d rules=%d", nTools, nPrompts, nRules)
	_ = pg.SetSetting(flag, "true")
}
