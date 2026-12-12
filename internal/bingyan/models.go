package bingyan

type Term struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	Weeks     int    `json:"weeks"`
	Current   bool   `json:"current"`
}

type Timetable struct {
	Term
	Courses []ScheduledCourse `json:"courses"`
	Events  []Event           `json:"events"`
}

type ScheduledCourse struct {
	Name    string   `json:"name"`
	Custom  bool     `json:"custom"`
	Lessons []Lesson `json:"lessons"`
}

type Lesson struct {
	Weekday     int    `json:"weekday"`
	Weeks       []int  `json:"weeks"`
	StartPeriod int    `json:"start_period"`
	EndPeriod   int    `json:"end_period"`
	Teacher     string `json:"teacher"`
	Location    string `json:"location"`
}

type Event struct {
	Name    string `json:"name"`
	Content string `json:"content,omitempty"`
	Date    string `json:"date"`
	Period  int    `json:"period"`
}

type Course struct {
	Name    string `json:"name"`
	Teacher string `json:"teacher"`
}

type CompletedCourse struct {
	Course
	Type    string   `json:"type"`
	Term    string   `json:"term"`
	Matched bool     `json:"matched"`
	Quality *float64 `json:"quality"`
}

type Page[T any] struct {
	Items    []T  `json:"items"`
	Page     int  `json:"page"`
	PageSize int  `json:"page_size"`
	HasMore  bool `json:"has_more"`
}

type WikiCategory struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
}

type Material struct {
	ID            string       `json:"id"`
	Title         string       `json:"title"`
	URL           string       `json:"url"`
	Tags          []string     `json:"tags"`
	DownloadCount int          `json:"download_count"`
	UpdatedAt     string       `json:"updated_at"`
	Category      WikiCategory `json:"category"`
}

type Detail struct {
	Course
	Credit          *float64       `json:"credit"`
	Quality         *float64       `json:"quality"`
	ReviewCount     int            `json:"review_count"`
	CompletionCount int            `json:"completion_count"`
	Ratings         map[string]int `json:"ratings"`
	Reviews         []Rating       `json:"reviews"`
}

type Rating struct {
	ID             string `json:"id"`
	Rating         string `json:"rating"`
	Content        string `json:"content"`
	Author         string `json:"author"`
	Anonymous      bool   `json:"anonymous"`
	FinalExamIntel bool   `json:"final_exam_intel"`
	Likes          int    `json:"likes"`
	ReplyCount     int    `json:"reply_count"`
	Time           string `json:"time"`
}
