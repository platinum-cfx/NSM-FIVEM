// SIXM Forum: Discourse-style user card + community stats for profile summaries.
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type forumCardPost struct {
	TopicID    int64  `json:"topicId"`
	TopicTitle string `json:"topicTitle"`
	PostNumber int    `json:"postNumber"`
	Excerpt    string `json:"excerpt"`
	CreatedAt  int64  `json:"createdAt"`
	CreatedStr string `json:"createdStr"`
	Likes      int    `json:"likes"`
}

type forumCardTopic struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Replies  int    `json:"replies"`
	Views    int    `json:"views"`
	Likes    int    `json:"likes"`
	Category string `json:"category"`
}

// forumUserStats scans the forum store for one user's community activity.
func forumUserStats(username string) (topics, posts, likesGiven, likesReceived int, recent []forumCardPost, top []forumCardTopic) {
	var all []forumCardPost
	forumMu.Lock()
	defer forumMu.Unlock()
	for i := range forum.Topics {
		t := forum.Topics[i]
		isAuthor := strings.EqualFold(t.AuthorUsername, username)
		if isAuthor {
			top = append(top, forumCardTopic{
				ID: t.ID, Title: t.Title, Replies: t.ReplyCount(), Views: t.Views,
				Likes: t.TotalLikes(), Category: t.CategorySlug,
			})
			topics++
		}
		for _, p := range t.Posts {
			if strings.EqualFold(p.AuthorUsername, username) {
				posts++
				likesReceived += len(p.Likes)
				ex := strings.TrimSpace(p.Content)
				if len(ex) > 140 {
					ex = ex[:140] + "…"
				}
				all = append(all, forumCardPost{
					TopicID: t.ID, TopicTitle: t.Title, PostNumber: p.PostNumber,
					Excerpt: ex, CreatedAt: p.CreatedAt,
					CreatedStr: formatRelativeTime(p.CreatedAt), Likes: len(p.Likes),
				})
			}
			for _, lu := range p.Likes {
				if strings.EqualFold(lu, username) {
					likesGiven++
				}
			}
		}
	}
	// Newest posts first, capped at 8.
	for i := len(all) - 1; i >= 0 && len(recent) < 8; i-- {
		recent = append(recent, all[i])
	}
	// Top topics by engagement (replies + views), capped at 5.
	for i := 0; i < len(top); i++ {
		for j := i + 1; j < len(top); j++ {
			if top[j].Replies+top[j].Views > top[i].Replies+top[i].Views {
				top[i], top[j] = top[j], top[i]
			}
		}
	}
	if len(top) > 5 {
		top = top[:5]
	}
	return
}

// apiForumUserCard serves the popover card data + profile-summary stats.
func apiForumUserCard(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("username"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	accMu.Lock()
	var pu *User
	for i := range acc.Users {
		if strings.EqualFold(acc.Users[i].Username, name) {
			var cp = acc.Users[i]
			pu = &cp
			break
		}
	}
	if pu == nil {
		accMu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"no such user"}`))
		return
	}
	seenMs := pu.LastSeen
	if seenMs <= 0 {
		seenMs = pu.LastLogin
	}
	seenStr := "not yet"
	if seenMs > 0 {
		seenStr = formatRelativeTime(seenMs / 1000)
		if time.Now().UnixMilli()-seenMs < 60_000 {
			seenStr = "now"
		}
	}
	card := map[string]interface{}{
		"username":      pu.Username,
		"displayName":   pu.EffectiveDisplayName(),
		"avatar":        pu.AvatarPath(),
		"title":         pu.EffectiveTitle(),
		"role":          pu.Role,
		"bio":           pu.Bio,
		"location":      pu.Location,
		"website":       pu.Website,
		"websiteURL":    safeWebsiteURL(pu.Website),
		"github":        pu.GitHubHandle(),
		"githubURL":     pu.GitHubURL(),
		"discord":       pu.DiscordTag,
		"bannerColor":   pu.EffectiveBannerColor(),
		"joined":        pu.CreatedAt,
		"joinedStr":     time.UnixMilli(pu.CreatedAt).Format("Jan 2, 2006"),
		"memberForDays": int((time.Now().UnixMilli() - pu.CreatedAt) / 86400000),
		"lastSeen":      seenMs,
		"lastSeenStr":   seenStr,
		"online":        seenMs > 0 && time.Now().UnixMilli()-seenMs < 5*60*1000,
		"profileURL":    "/u/" + url.PathEscape(pu.Username),
	}
	accMu.Unlock()
	me := currentUser(r)
	card["isSelf"] = me != nil && strings.EqualFold(me.Username, name)

	topics, posts, likesGiven, likesReceived, recent, top := forumUserStats(name)
	card["stats"] = map[string]int{
		"topics": topics, "posts": posts,
		"likesGiven": likesGiven, "likesReceived": likesReceived,
	}
	card["recentPosts"] = recent
	card["topTopics"] = top
	_ = json.NewEncoder(w).Encode(card)
}
