package export

import "fmt"

type connection struct {
	parent, field, fields, child string
}

const commentFields = "id databaseId body url createdAt updatedAt author { login }"

var queries = map[string]connection{
	"review_threads":      {"PullRequest", "reviewThreads", "id isResolved isOutdated path line", "thread_comments"},
	"thread_comments":     {"PullRequestReviewThread", "comments", commentFields + " replyTo { id }", ""},
	"discussions":         {"Repository", "discussions", commentFields + " number title category { id name } answer { id }", "discussion_comments"},
	"discussion_comments": {"Discussion", "comments", commentFields, "replies"},
	"replies":             {"DiscussionComment", "replies", commentFields, ""},
}

type page struct {
	Nodes []record `json:"nodes"`
	Info  *struct {
		More   bool   `json:"hasNextPage"`
		Cursor string `json:"endCursor"`
	} `json:"pageInfo"`
}

// Paginate each parent independently. Keep usable nodes from partial responses.
func (x *exporter) graph(kind, id string) {
	if id == "" || x.Client.Token == "" {
		x.fail(kind)
		return
	}
	q := queries[kind]
	query := fmt.Sprintf(`query($id:ID!,$after:String){
 node(id:$id){... on %s {items:%s(first:50,after:$after){
 pageInfo{hasNextPage endCursor} nodes{%s}
 }} }}`, q.parent, q.field, q.fields)
	vars := map[string]any{"id": id, "after": nil}
	seen := map[string]bool{}
	for range 10000 {
		var result struct {
			Data   struct{ Node struct{ Items page } }
			Errors []any
		}
		if err := x.Client.GraphQL(x.ctx, query, vars, &result); err != nil {
			x.fail(kind)
			return
		}
		p := result.Data.Node.Items
		if len(result.Errors) > 0 || p.Nodes == nil || p.Info == nil {
			x.fail(kind)
		}
		for _, node := range p.Nodes {
			if node.str("id") == "" {
				x.fail(kind)
				continue
			}
			node["parent_id"] = id
			x.add(kind, node)
			if q.child != "" {
				x.graph(q.child, node.str("id"))
			}
		}
		if p.Info == nil || !p.Info.More {
			return
		}
		cursor := p.Info.Cursor
		if cursor == "" || seen[cursor] {
			break
		}
		seen[cursor] = true
		vars["after"] = cursor
	}
	x.fail(kind)
}
