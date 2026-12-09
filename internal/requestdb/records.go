package requestdb

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound 表示请求记录不存在
var ErrNotFound = errors.New("请求记录不存在")

// recordScan 保存扫描一条请求记录时的结构与原始字段
type recordScan struct {
	row      Row
	at       int64
	costUSD  sql.NullFloat64
	attempts string
}

// recordColumn 定义请求记录的一列：SQL 列名、扫描目标与 CSV 导出取值，确保 SQL、扫描、表头与 CSV 共用同一顺序
type recordColumn struct {
	name string
	scan func(*recordScan) any
	csv  func(*recordScan) string
}

// recordColumns 是请求记录表的完整有序列定义
var recordColumns = []recordColumn{
	{name: "id", scan: func(s *recordScan) any { return &s.row.ID }, csv: func(s *recordScan) string { return s.row.ID }},
	{name: "time", scan: func(s *recordScan) any { return &s.at }, csv: func(s *recordScan) string { return time.UnixMilli(s.at).UTC().Format(time.RFC3339Nano) }},
	{name: "client_request_id", scan: func(s *recordScan) any { return &s.row.ClientRequestID }, csv: func(s *recordScan) string { return csvText(s.row.ClientRequestID) }},
	{name: "response_id", scan: func(s *recordScan) any { return &s.row.ResponseID }, csv: func(s *recordScan) string { return csvText(s.row.ResponseID) }},
	{name: "protocol", scan: func(s *recordScan) any { return &s.row.Protocol }, csv: func(s *recordScan) string { return s.row.Protocol }},
	{name: "path", scan: func(s *recordScan) any { return &s.row.Path }, csv: func(s *recordScan) string { return csvText(s.row.Path) }},
	{name: "api_key", scan: func(s *recordScan) any { return &s.row.APIKey }, csv: func(s *recordScan) string { return csvText(s.row.APIKey) }},
	{name: "client_ip", scan: func(s *recordScan) any { return &s.row.ClientIP }, csv: func(s *recordScan) string { return s.row.ClientIP }},
	{name: "user_agent", scan: func(s *recordScan) any { return &s.row.UserAgent }, csv: func(s *recordScan) string { return csvText(s.row.UserAgent) }},
	{name: "stream", scan: func(s *recordScan) any { return &s.row.Stream }, csv: func(s *recordScan) string { return strconv.FormatBool(s.row.Stream) }},
	{name: "model", scan: func(s *recordScan) any { return &s.row.Model }, csv: func(s *recordScan) string { return csvText(s.row.Model) }},
	{name: "upstream_model", scan: func(s *recordScan) any { return &s.row.UpstreamModel }, csv: func(s *recordScan) string { return csvText(s.row.UpstreamModel) }},
	{name: "model_version", scan: func(s *recordScan) any { return &s.row.ModelVersion }, csv: func(s *recordScan) string { return csvText(s.row.ModelVersion) }},
	{name: "request_type", scan: func(s *recordScan) any { return &s.row.RequestType }, csv: func(s *recordScan) string { return csvText(s.row.RequestType) }},
	{name: "prompt_tier", scan: func(s *recordScan) any { return &s.row.PromptTier }, csv: func(s *recordScan) string { return s.row.PromptTier }},
	{name: "cascade_id", scan: func(s *recordScan) any { return &s.row.CascadeID }, csv: func(s *recordScan) string { return csvText(s.row.CascadeID) }},
	{name: "step_index", scan: func(s *recordScan) any { return &s.row.StepIndex }, csv: func(s *recordScan) string { return strconv.Itoa(s.row.StepIndex) }},
	{name: "account", scan: func(s *recordScan) any { return &s.row.Account }, csv: func(s *recordScan) string { return csvText(s.row.Account) }},
	{name: "quota_group", scan: func(s *recordScan) any { return &s.row.QuotaGroup }, csv: func(s *recordScan) string { return s.row.QuotaGroup }},
	{name: "status", scan: func(s *recordScan) any { return &s.row.Status }, csv: func(s *recordScan) string { return strconv.Itoa(s.row.Status) }},
	{name: "state", scan: func(s *recordScan) any { return &s.row.State }, csv: func(s *recordScan) string { return s.row.State }},
	{name: "error_phase", scan: func(s *recordScan) any { return &s.row.ErrorPhase }, csv: func(s *recordScan) string { return s.row.ErrorPhase }},
	{name: "upstream_status", scan: func(s *recordScan) any { return &s.row.UpstreamStatus }, csv: func(s *recordScan) string { return strconv.Itoa(s.row.UpstreamStatus) }},
	{name: "error_code", scan: func(s *recordScan) any { return &s.row.ErrorCode }, csv: func(s *recordScan) string { return csvText(s.row.ErrorCode) }},
	{name: "duration_ms", scan: func(s *recordScan) any { return &s.row.DurationMS }, csv: func(s *recordScan) string { return strconv.FormatInt(s.row.DurationMS, 10) }},
	{name: "first_event_ms", scan: func(s *recordScan) any { return &s.row.FirstEventMS }, csv: func(s *recordScan) string { return strconv.FormatInt(s.row.FirstEventMS, 10) }},
	{name: "queue_ms", scan: func(s *recordScan) any { return &s.row.QueueMS }, csv: func(s *recordScan) string { return strconv.FormatInt(s.row.QueueMS, 10) }},
	{name: "input_tokens", scan: func(s *recordScan) any { return &s.row.InputTokens }, csv: func(s *recordScan) string { return strconv.FormatInt(s.row.InputTokens, 10) }},
	{name: "cached_tokens", scan: func(s *recordScan) any { return &s.row.CachedTokens }, csv: func(s *recordScan) string { return strconv.FormatInt(s.row.CachedTokens, 10) }},
	{name: "reasoning_tokens", scan: func(s *recordScan) any { return &s.row.ReasoningTokens }, csv: func(s *recordScan) string { return strconv.FormatInt(s.row.ReasoningTokens, 10) }},
	{name: "reply_tokens", scan: func(s *recordScan) any { return &s.row.ReplyTokens }, csv: func(s *recordScan) string { return strconv.FormatInt(s.row.ReplyTokens, 10) }},
	{name: "tool_calls", scan: func(s *recordScan) any { return &s.row.ToolCalls }, csv: func(s *recordScan) string { return strconv.Itoa(s.row.ToolCalls) }},
	{name: "cost_usd", scan: func(s *recordScan) any { return &s.costUSD }, csv: func(s *recordScan) string {
		if !s.costUSD.Valid {
			return ""
		}
		return strconv.FormatFloat(s.costUSD.Float64, 'f', -1, 64)
	}},
	{name: "error", scan: func(s *recordScan) any { return &s.row.Error }, csv: func(s *recordScan) string { return csvText(s.row.Error) }},
	{name: "attempts", scan: func(s *recordScan) any { return &s.attempts }, csv: func(s *recordScan) string {
		if s.attempts == "" {
			return "[]"
		}
		return s.attempts
	}},
	{name: "first_output_ms", scan: func(s *recordScan) any { return &s.row.FirstOutputMS }, csv: func(s *recordScan) string { return strconv.FormatInt(s.row.FirstOutputMS, 10) }},
}

// csvHeader 与 rowColumns 由 recordColumns 派生，保持列名与顺序唯一来源
var (
	csvHeader  = buildCSVHeader()
	rowColumns = strings.Join(csvHeader, ", ")
)

func buildCSVHeader() []string {
	header := make([]string, len(recordColumns))
	for i, col := range recordColumns {
		header[i] = col.name
	}
	return header
}

func (s *recordScan) targets() []any {
	dest := make([]any, len(recordColumns))
	for i, col := range recordColumns {
		dest[i] = col.scan(s)
	}
	return dest
}

// Cursor 是请求记录的分页位置，下一页从该记录之后的更早记录开始
type Cursor struct {
	Time time.Time
	ID   string
}

// Encode 把分页位置编码为 URL 安全的文本
func (cursor Cursor) Encode() string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(cursor.Time.UnixMilli(), 10) + "|" + cursor.ID))
}

// DecodeCursor 解析 Encode 生成的分页位置
func DecodeCursor(value string) (Cursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	at, id, found := strings.Cut(string(raw), "|")
	milliseconds, parseErr := strconv.ParseInt(at, 10, 64)
	if err != nil || !found || parseErr != nil || id == "" {
		return Cursor{}, fmt.Errorf("cursor 无效")
	}
	return Cursor{Time: time.UnixMilli(milliseconds).UTC(), ID: id}, nil
}

// RecordQuery 选择请求记录的完成时间范围、维度筛选、状态码、关键字与分页位置
type RecordQuery struct {
	From time.Time
	To   time.Time
	// Filters 按维度限定取值，同一维度的多个取值为或关系
	Filters map[string][]string
	// Status 为 0 时不限状态码
	Status int
	// Search 匹配请求 ID、客户端请求 ID、响应 ID、cascade_id 与错误文本
	Search string
	Before *Cursor
	Limit  int
}

// Detail 是一条请求记录、公开协议正文与按尝试顺序排列的上游正文
type Detail struct {
	Record   Row    `json:"record"`
	Body     *Body  `json:"body"`
	Upstream []Body `json:"upstream"`
}

// recordFilter 返回范围、筛选、状态码与关键字对应的 SQL 条件与参数
func recordFilter(query RecordQuery) (string, []any) {
	clause, args := filterSQL(query.Filters)
	clause = ` WHERE time >= ? AND time < ?` + clause
	args = append([]any{query.From.UnixMilli(), query.To.UnixMilli()}, args...)
	if query.Status != 0 {
		clause += ` AND status = ?`
		args = append(args, query.Status)
	}
	if query.Search != "" {
		pattern := likePattern(query.Search)
		clause += ` AND (id LIKE ? ESCAPE '\' OR client_request_id LIKE ? ESCAPE '\' OR response_id LIKE ? ESCAPE '\'` +
			` OR cascade_id LIKE ? ESCAPE '\' OR error LIKE ? ESCAPE '\')`
		args = append(args, pattern, pattern, pattern, pattern, pattern)
	}
	return clause, args
}

// likePattern 返回匹配包含 search 的文本的 LIKE 模式，search 中的通配符以反斜杠转义
func likePattern(search string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search) + "%"
}

// Records 按完成时间倒序返回一页请求记录，next 为 nil 表示没有更早的记录
func (store *Store) Records(ctx context.Context, query RecordQuery) ([]Row, *Cursor, error) {
	clause, args := recordFilter(query)
	if before := query.Before; before != nil {
		clause += ` AND (time < ? OR time = ? AND id < ?)`
		args = append(args, before.Time.UnixMilli(), before.Time.UnixMilli(), before.ID)
	}
	rows, err := store.db.QueryContext(ctx, `SELECT `+rowColumns+` FROM requests`+clause+` ORDER BY time DESC, id DESC LIMIT ?`,
		append(args, query.Limit+1)...)
	if err != nil {
		return nil, nil, err
	}
	items := []Row{}
	for rows.Next() {
		row, err := scanRow(rows)
		if err != nil {
			return nil, nil, errors.Join(err, rows.Close())
		}
		items = append(items, row)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, nil, err
	}
	if len(items) <= query.Limit {
		return items, nil, nil
	}
	items = items[:query.Limit]
	last := items[len(items)-1]
	return items, &Cursor{Time: last.Time, ID: last.ID}, nil
}

// csvText 为可能被电子表格当作公式的文本加单引号前缀
func csvText(value string) string {
	if value != "" && strings.ContainsRune("=+-@\t\r", rune(value[0])) {
		return "'" + value
	}
	return value
}

// ExportRecords 以带 BOM 的 UTF-8 CSV 按完成时间倒序写出范围内全部符合条件的请求记录
func (store *Store) ExportRecords(ctx context.Context, query RecordQuery, output io.Writer) error {
	clause, args := recordFilter(query)
	rows, err := store.db.QueryContext(ctx, `SELECT `+rowColumns+` FROM requests`+clause+` ORDER BY time DESC, id DESC`, args...)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(output, "\xef\xbb\xbf"); err != nil {
		return errors.Join(err, rows.Close())
	}
	writer := csv.NewWriter(output)
	if err := writer.Write(csvHeader); err != nil {
		return errors.Join(err, rows.Close())
	}
	line := make([]string, len(recordColumns))
	var scan recordScan
	dest := scan.targets()
	for rows.Next() {
		scan = recordScan{}
		if err := rows.Scan(dest...); err != nil {
			return errors.Join(err, rows.Close())
		}
		for i, col := range recordColumns {
			line[i] = col.csv(&scan)
		}
		if err := writer.Write(line); err != nil {
			return errors.Join(err, rows.Close())
		}
	}
	writer.Flush()
	return errors.Join(rows.Err(), rows.Close(), writer.Error())
}

// Detail 返回一条请求记录、公开协议正文与上游尝试正文，未保存的公开正文为 nil
func (store *Store) Detail(ctx context.Context, id string) (Detail, error) {
	rows, err := store.db.QueryContext(ctx, `SELECT `+rowColumns+` FROM requests WHERE id = ?`, id)
	if err != nil {
		return Detail{}, err
	}
	var detail Detail
	found := rows.Next()
	if found {
		detail.Record, err = scanRow(rows)
	}
	if err := errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return Detail{}, err
	}
	if !found {
		return Detail{}, ErrNotFound
	}
	rows, err = store.db.QueryContext(ctx, `SELECT request, request_size, response, response_size FROM request_bodies WHERE id = ?`, id)
	if err != nil {
		return Detail{}, err
	}
	if rows.Next() {
		body, err := scanBody(rows)
		if err != nil {
			return Detail{}, errors.Join(err, rows.Close())
		}
		detail.Body = &body
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return Detail{}, err
	}
	rows, err = store.db.QueryContext(ctx, `SELECT request, request_size, response, response_size FROM upstream_bodies WHERE id = ? ORDER BY attempt`, id)
	if err != nil {
		return Detail{}, err
	}
	detail.Upstream = []Body{}
	for rows.Next() {
		body, err := scanBody(rows)
		if err != nil {
			return Detail{}, errors.Join(err, rows.Close())
		}
		detail.Upstream = append(detail.Upstream, body)
	}
	return detail, errors.Join(rows.Err(), rows.Close())
}

// scanBody 读取一行压缩的请求与响应正文并还原
func scanBody(rows *sql.Rows) (Body, error) {
	var body Body
	var request, response []byte
	err := rows.Scan(&request, &body.RequestSize, &response, &body.ResponseSize)
	if err != nil {
		return Body{}, err
	}
	if body.Request, err = decompress(request); err != nil {
		return Body{}, err
	}
	body.Response, err = decompress(response)
	return body, err
}

// scanRow 读取 recordColumns 对应的一行
func scanRow(rows *sql.Rows) (Row, error) {
	var scan recordScan
	if err := rows.Scan(scan.targets()...); err != nil {
		return Row{}, err
	}
	scan.row.Time = time.UnixMilli(scan.at).UTC()
	if scan.costUSD.Valid {
		scan.row.CostUSD = &scan.costUSD.Float64
	}
	return scan.row, json.Unmarshal([]byte(scan.attempts), &scan.row.Attempts)
}
