package export

import "fmt"

const projectFields = `
 __typename
 ... on ProjectV2FieldCommon { id name dataType }
 ... on ProjectV2SingleSelectField { options { id name } }
 ... on ProjectV2IterationField { configuration { iterations { id title startDate duration } } }
`
const projectItems = `
 id type createdAt updatedAt isArchived
 content {
 __typename
 ... on Issue { id number title url repository { id nameWithOwner } }
 ... on PullRequest { id number title url repository { id nameWithOwner } }
 ... on DraftIssue { id title body }
 }
`
const projectValues = `
 __typename
 ... on ProjectV2ItemFieldTextValue { text
     field { ... on ProjectV2FieldCommon { id name } } }
 ... on ProjectV2ItemFieldNumberValue { number
     field { ... on ProjectV2FieldCommon { id name } } }
 ... on ProjectV2ItemFieldDateValue { date
     field { ... on ProjectV2FieldCommon { id name } } }
 ... on ProjectV2ItemFieldSingleSelectValue { name optionId
     field { ... on ProjectV2FieldCommon { id name } } }
 ... on ProjectV2ItemFieldIterationValue { title iterationId
     field { ... on ProjectV2FieldCommon { id name } } }
 ... on ProjectV2ItemFieldMilestoneValue { milestone { id title }
     field { ... on ProjectV2FieldCommon { id name } } }
 ... on ProjectV2ItemFieldRepositoryValue { repository { id nameWithOwner }
     field { ... on ProjectV2FieldCommon { id name } } }
 ... on ProjectV2ItemFieldLabelValue { labels(first:100){nodes{id name} pageInfo{hasNextPage}}
     field { ... on ProjectV2FieldCommon { id name } } }
 ... on ProjectV2ItemFieldUserValue { users(first:100){nodes{id login} pageInfo{hasNextPage}}
     field { ... on ProjectV2FieldCommon { id name } } }
 ... on ProjectV2ItemFieldPullRequestValue { pullRequests(first:100){nodes{id url} pageInfo{hasNextPage}}
     field { ... on ProjectV2FieldCommon { id name } } }
`

func (s *session) nodes(kind, id string, q connection) []record {
	s.row(kind)
	query := fmt.Sprintf(`query($id:ID!,$after:String){
 node(id:$id){... on %s {items:%s(first:50,after:$after){
 pageInfo{hasNextPage endCursor} nodes{%s}
 }} }}`, q.parent, q.field, q.fields)
	vars := map[string]any{"id": id, "after": nil}
	seen := map[string]bool{}
	rows := []record{}
	for range 10000 {
		var result struct {
			Data   struct{ Node struct{ Items page } }
			Errors []struct{ Type string }
		}
		if err := s.client.GraphQL(s.ctx, query, vars, &result); err != nil {
			s.problem(kind, err)
			return rows
		}
		p := result.Data.Node.Items
		if len(result.Errors) > 0 {
			for _, problem := range result.Errors {
				switch problem.Type {
				case "FORBIDDEN":
					s.gap(kind, "denied")
				case "NOT_FOUND":
					s.gap(kind, "unavailable")
				default:
					s.gap(kind, "failed")
				}
			}
		} else if p.Nodes == nil || p.Info == nil {
			s.gap(kind, "failed")
		}
		for _, node := range p.Nodes {
			if node == nil {
				s.gap(kind, "unavailable")
				continue
			}
			s.save(kind, id, node)
			rows = append(rows, node)
		}
		if p.Info == nil || !p.Info.More {
			return rows
		}
		cursor := p.Info.Cursor
		if cursor == "" || seen[cursor] {
			break
		}
		seen[cursor] = true
		vars["after"] = cursor
	}
	s.gap(kind, "failed")
	return rows
}

func (s *session) projects(owner, id string) {
	if s.client.Token == "" || id == "" {
		s.gap("projects", "unavailable")
		return
	}
	boards := s.nodes("projects", id, connection{
		parent: owner, field: "projectsV2", fields: "id number title url closed updatedAt",
	})
	for _, board := range boards {
		key := board.str("id")
		if key == "" {
			s.gap("projects", "failed")
			continue
		}
		s.nodes("fields", key, connection{parent: "ProjectV2", field: "fields", fields: projectFields})
		items := s.nodes("items", key, connection{parent: "ProjectV2", field: "items", fields: projectItems})
		for _, item := range items {
			if item["content"] == nil {
				s.gap("items", "unavailable")
			}
			if item.str("id") == "" {
				s.gap("items", "failed")
				continue
			}
			values := s.nodes("values", item.str("id"), connection{
				parent: "ProjectV2Item", field: "fieldValues", fields: projectValues,
			})
			for _, v := range values {
				if v["field"] == nil {
					s.gap("values", "unsupported")
				}
				for _, key := range []string{"labels", "users", "pullRequests"} {
					group, _ := v[key].(map[string]any)
					info, _ := group["pageInfo"].(map[string]any)
					if info["hasNextPage"] == true {
						s.gap("values", "limited")
					}
				}
			}
		}
	}
}
