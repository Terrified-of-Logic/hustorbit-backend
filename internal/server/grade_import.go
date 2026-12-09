package server

import (
	"encoding/csv"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/academic"
	"hustorbit-backend/internal/store"
)

func (a *api) previewGradeImport(c *gin.Context) { a.importGrades(c, false) }

func (a *api) commitGradeImport(c *gin.Context) { a.importGrades(c, true) }

func (a *api) importGrades(c *gin.Context, commit bool) {
	var input struct {
		CSV string `json:"csv"`
	}
	if !readJSON(c, &input) {
		return
	}
	rows, err := parseGradeImport(input.CSV)
	if err != nil {
		validationError(c, "csv", err.Error())
		return
	}
	blocked, err := a.store.ImportGrades(c.Request.Context(), currentUser(c).ID, rows, commit)
	if err != nil {
		a.fail(c, err)
		return
	}
	if commit && blocked {
		writeError(c, http.StatusUnprocessableEntity, "IMPORT_CONFLICT", "请先核对冲突或缺失的成绩行", gin.H{"rows": rows})
		return
	}
	c.JSON(http.StatusOK, gin.H{"rows": rows})
}

func parseGradeImport(contents string) ([]store.GradeImportRow, error) {
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(contents, "\uFEFF")))
	header, err := reader.Read()
	if err != nil {
		return nil, errors.New("CSV 须包含表头和成绩行")
	}
	columns := make(map[string]int, len(header))
	for index, name := range header {
		name = strings.TrimSpace(name)
		switch name {
		case "name", "term", "score", "credits", "courseId", "courseCode", "category", "retake":
		default:
			return nil, errors.New("CSV 含未知列名")
		}
		if _, duplicate := columns[name]; duplicate {
			return nil, errors.New("CSV 含重复列名")
		}
		columns[name] = index
	}
	for _, name := range []string{"name", "term", "score", "credits"} {
		if _, ok := columns[name]; !ok {
			return nil, errors.New("CSV 须包含 name、term、score、credits 四列")
		}
	}
	items := make([]store.GradeImportRow, 0)
	for len(items) <= 100 {
		values, err := reader.Read()
		if err == io.EOF {
			break
		}
		row := store.GradeImportRow{Status: "missing"}
		if err != nil {
			var parse *csv.ParseError
			if !errors.As(err, &parse) || !errors.Is(err, csv.ErrFieldCount) {
				return nil, errors.New("CSV 格式不正确，请检查引号和分隔符")
			}
			row.Row, row.Message = parse.StartLine, "列数和表头不一致"
		} else {
			row.Row, _ = reader.FieldPos(0)
			row.Grade, row.Message = gradeImportInput(values, columns)
		}
		items = append(items, row)
	}
	if len(items) == 0 || len(items) > 100 {
		return nil, errors.New("每批可导入 1–100 条成绩")
	}
	return items, nil
}

func gradeImportInput(values []string, columns map[string]int) (*academic.GradeInput, string) {
	get := func(name string) string {
		if index, ok := columns[name]; ok {
			return strings.TrimSpace(values[index])
		}
		return ""
	}
	name, term := get("name"), get("term")
	score, errScore := strconv.ParseFloat(get("score"), 64)
	credits, errCredits := strconv.ParseFloat(get("credits"), 64)
	if name == "" || utf8.RuneCountInString(name) > 50 || term == "" ||
		errScore != nil || math.IsNaN(score) || score < 0 || score > 100 ||
		errCredits != nil || math.IsNaN(credits) || credits < 0.5 || credits > 10 {
		return nil, "需要课程名、学期、0–100 分成绩和 0.5–10 学分"
	}
	category := get("category")
	switch category {
	case "", "必修", "限选", "任选", "实践":
	default:
		return nil, "课程类别须填写必修、限选、任选或实践"
	}
	retake := false
	if text := get("retake"); text != "" {
		var err error
		retake, err = strconv.ParseBool(text)
		if err != nil {
			return nil, "重修列须填写 true 或 false"
		}
	}
	return &academic.GradeInput{Name: name, Term: term, Score: score, Credits: credits,
		Category: category, Retake: retake, CourseID: get("courseId"), CourseCode: get("courseCode")}, ""
}
