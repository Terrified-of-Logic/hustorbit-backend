// Package bingyan implements the limited, authenticated Bingyan integration.
package bingyan

import "time"

type Route int

const (
	Me Route = iota
	Terms
	TermDetail
	Days
	Completed
	Search
	CourseDetail
	Review
	WikiSearch
	WikiCategories
	WikiDetail
	HotPosts
	HotSearch
)

type Endpoint struct {
	LocalPath    string
	UpstreamPath string
	Param        string
	Scope        string
	TTL          time.Duration
}

const personalTTL = 15 * time.Minute
const catalogTTL = 24 * time.Hour

var Endpoints = [...]Endpoint{
	Me:             {"/me", "/v1/me", "", "profile:self:read", 0},
	Terms:          {"/schedule/terms", "/v1/schedule/terms", "", "schedule:self:read", personalTTL},
	TermDetail:     {"/schedule/terms/:termId", "/v1/schedule/terms", "termId", "schedule:self:read", personalTTL},
	Days:           {"/schedule/days", "/v1/schedule/days", "", "schedule:self:read", personalTTL},
	Completed:      {"/courses/completed", "/v1/me/courses/completed", "", "courses:self:read", personalTTL},
	Search:         {"/courses/search", "/v1/courses/search", "", "courses:public:read", catalogTTL},
	CourseDetail:   {"/courses/detail", "/v1/courses/detail", "", "courses:public:read", catalogTTL},
	Review:         {"/courses/reviews/:reviewId", "/v1/courses/reviews", "reviewId", "courses:public:read", catalogTTL},
	WikiSearch:     {"/wiki/search", "/v1/wiki/search", "", "wiki:public:read", catalogTTL},
	WikiCategories: {"/wiki/categories", "/v1/wiki/categories", "", "wiki:public:read", catalogTTL},
	WikiDetail:     {"/wiki/pages/:pageId", "/v1/wiki/pages", "pageId", "wiki:public:read", catalogTTL},
	HotPosts:       {"/hot/posts", "/v1/hot/posts", "", "hot:public:read", personalTTL},
	HotSearch:      {"/hot/search", "/v1/hot/search", "", "hot:public:read", personalTTL},
}
