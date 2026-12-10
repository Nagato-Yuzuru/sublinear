package config

import "slices"

// The catalog is sublinear's reviewed decision about every tool Linear's MCP
// server offered on 2026-12-10. A tool missing from both lists has not been
// reviewed: it stays hidden, and the proxy reports it so that it gets a
// decision here.
//
// Writes inside Linear are recorded and can be undone, so the line is drawn
// at what cannot be: anything that leaves Linear, deletes, or changes the
// structure the person owns.

// catalogExposed lists the tools an agent is offered.
func catalogExposed() []string {
	return []string{
		// Reads. Linear marks them readOnlyHint, except whoami.
		"extract_images",
		"get_agent_skill",
		"get_attachment",
		"get_diff",
		"get_diff_threads",
		"get_document",
		"get_initiative",
		"get_issue",
		"get_issue_status",
		"get_milestone",
		"get_notifications",
		"get_project",
		"get_release",
		"get_release_note",
		"get_status_updates",
		"get_team",
		"get_template",
		"get_triage_responsibility",
		"get_user",
		"get_workspace",
		"list_agent_skills",
		"list_comments",
		"list_custom_views",
		"list_cycles",
		"list_diffs",
		"list_documents",
		"list_home_resources",
		"list_initiative_labels",
		"list_initiatives",
		"list_issue_labels",
		"list_issue_statuses",
		"list_issues",
		"list_milestones",
		"list_project_labels",
		"list_projects",
		"list_release_notes",
		"list_release_pipelines",
		"list_releases",
		"list_review_criteria",
		"list_teams",
		"list_templates",
		"list_users",
		"search_documentation",
		"whoami",

		// The agent's own work: issues and comments, which the guard vets.
		"save_issue",
		"save_comment",

		// Files and links attached to that work.
		"prepare_file_upload",
		"prepare_attachment_upload",
		"create_attachment",
		"create_attachment_from_upload",

		// The app's own notifications.
		"mark_notification",

		// Documents stay inside Linear until they are shared, and sharing is hidden.
		"save_document",
	}
}

// catalogHidden lists the tools an agent is not offered.
func catalogHidden() []string {
	return []string{
		// Deletions.
		"delete_attachment",
		"delete_comment",
		"delete_diff_comment",
		"delete_home_resource",
		"delete_review_criterion",
		"delete_status_update",

		// Sharing makes Linear content visible outside the workspace.
		"share_document",
		"share_issue",
		"unshare_document",
		"unshare_issue",

		// Diffs act on the pull request in the code host: merging, reviewing,
		// commenting, and pushing changes all leave Linear.
		"merge_diff",
		"submit_diff_review",
		"save_diff_comment",
		"update_diff",
		"update_diff_finding",
		"resolve_diff_thread",
		"request_linear_review",

		// Labels are the person's vocabulary.
		"create_initiative_label",
		"create_issue_label",
		"save_initiative_label",
		"save_issue_label",
		"save_project_label",
		"retire_initiative_label",
		"retire_issue_label",
		"retire_project_label",
		"restore_initiative_label",
		"restore_issue_label",
		"restore_project_label",

		// Projects, milestones, and initiatives are the plan the person owns;
		// status updates speak for it.
		"save_initiative",
		"save_milestone",
		"save_project",
		"save_status_update",

		// Releases and their notes are written for readers outside the team.
		"save_release",
		"save_release_note",

		// Workspace settings.
		"save_home_pin",
		"save_home_section",
		"save_review_criterion",
	}
}

// catalogDecision reports whether the catalog exposes the tool called name,
// and whether the catalog has reviewed it at all.
func catalogDecision(name string) (exposed, reviewed bool) {
	if slices.Contains(catalogExposed(), name) {
		return true, true
	}
	return false, slices.Contains(catalogHidden(), name)
}
