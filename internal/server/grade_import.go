package server

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/store"
)

func (a *api) previewGradeImport(c *gin.Context) { a.importGrades(c, false) }

func (a *api) commitGradeImport(c *gin.Context) { a.importGrades(c, true) }

func (a *api) importGrades(c *gin.Context, commit bool) {
	var input struct {
		CSV   string `json:"csv"`
		Edits []struct {
			Row            int           `json:"row"`
			Grade          *gradeRequest `json:"grade"`
			Skip           bool          `json:"skip"`
			ReplaceVersion string        `json:"replaceVersion"`
		} `json:"edits"`
	}
	if !readJSONLimit(c, &input, 96<<10) {
		return
	}
	scale, err := a.gradeScale(c)
	if err != nil {
		a.fail(c, err)
		return
	}
	rows, err := parseGradeImport(input.CSV, scale)
	if err != nil {
		validationError(c, "csv", err.Error())
		return
	}
	byLine := map[int]*store.GradeImportRow{}
	for i := range rows {
		byLine[rows[i].Row] = &rows[i]
	}
	for _, edit := range input.Edits {
		row, ok := byLine[edit.Row]
		if !ok {
			validationError(c, "edits", "修改的成绩行不存在或重复")
			return
		}
		delete(byLine, edit.Row)
		row.Skip, row.ReplaceVersion = edit.Skip, edit.ReplaceVersion
		if edit.Grade != nil {
			readGradeImportRow(row, *edit.Grade, scale)
		}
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

func parseGradeImport(contents string, scale map[string]float64) ([]store.GradeImportRow, error) {
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(contents, "\uFEFF")))
	header, err := reader.Read()
	if err != nil {
		return nil, errors.New("CSV 须包含表头和成绩行")
	}
	columns := make(map[string]int, len(header))
	for index, name := range header {
		name = strings.TrimSpace(name)
		switch name {
		case "name", "term", "score", "credits", "courseId", "courseCode", "category", "retake", "instructor", "gradeLabel", "gradedOn":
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
			readGradeImportCSV(&row, values, columns, scale)
		}
		items = append(items, row)
	}
	if len(items) == 0 || len(items) > 100 {
		return nil, errors.New("每批可导入 1–100 条成绩")
	}
	return items, nil
}

func readGradeImportCSV(row *store.GradeImportRow, values []string, columns map[string]int, scale map[string]float64) {
	get := func(name string) string {
		if pos, ok := columns[name]; ok {
			return strings.TrimSpace(values[pos])
		}
		return ""
	}
	numeric := func(name string) *float64 {
		if value, err := strconv.ParseFloat(get(name), 64); err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) {
			return &value
		}
		return nil
	}
	input := gradeRequest{Name: get("name"), Term: get("term"), Score: numeric("score"), Credits: numeric("credits"),
		CourseID: get("courseId"), CourseCode: get("courseCode"), Category: get("category"),
		Instructor: get("instructor"), GradeLabel: get("gradeLabel"), GradedOn: get("gradedOn")}
	if text := get("retake"); text != "" {
		value, err := strconv.ParseBool(text)
		if err != nil {
			row.Draft, _ = json.Marshal(input)
			row.Message = "重修列须填写 true 或 false"
			return
		}
		input.Retake = value
	}
	readGradeImportRow(row, input, scale)
}

func readGradeImportRow(row *store.GradeImportRow, input gradeRequest, scale map[string]float64) {
	grade, fields := validateGrade(input, scale)
	row.Grade, row.Draft, row.Message = nil, nil, ""
	for _, field := range []string{"name", "term", "score", "credits", "category", "gradeLabel", "gradedOn", "instructor"} {
		if message, ok := fields[field].(string); ok {
			row.Draft, _ = json.Marshal(input)
			row.Message = message
			return
		}
	}
	row.Grade = &grade
}
