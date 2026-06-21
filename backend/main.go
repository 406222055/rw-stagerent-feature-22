package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const listenAddr = "127.0.0.1:3417"

var baseDir = detectBaseDir()

type OrderStatus string

const (
	StatusReserved OrderStatus = "reserved"
	StatusOutbound OrderStatus = "outbound"
	StatusReturned OrderStatus = "returned"
	StatusSettled  OrderStatus = "settled"
	StatusCanceled OrderStatus = "canceled"
)

type Equipment struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Stock          int     `json:"stock"`
	Available      int     `json:"available"`
	DailyRate      float64 `json:"dailyRate"`
	ReplacementFee float64 `json:"replacementFee"`
}

type EquipmentLine struct {
	EquipmentID string `json:"equipmentId"`
	Quantity    int    `json:"quantity"`
}

type ChargeLine struct {
	Label  string  `json:"label"`
	Amount float64 `json:"amount"`
}

type Event struct {
	At     string `json:"at"`
	Action string `json:"action"`
	Note   string `json:"note"`
}

type Order struct {
	ID             string          `json:"id"`
	ClientName     string          `json:"clientName"`
	EventName      string          `json:"eventName"`
	StartDate      string          `json:"startDate"`
	EndDate        string          `json:"endDate"`
	Status         OrderStatus     `json:"status"`
	Deposit        float64         `json:"deposit"`
	TransportFee   float64         `json:"transportFee"`
	SetupFee       float64         `json:"setupFee"`
	Discount       float64         `json:"discount"`
	Lines          []EquipmentLine `json:"lines"`
	Charges        []ChargeLine    `json:"charges"`
	DamageFee      float64         `json:"damageFee"`
	OverdueFee     float64         `json:"overdueFee"`
	RefundAmount   float64         `json:"refundAmount"`
	PayableAmount  float64         `json:"payableAmount"`
	CancelFee      float64         `json:"cancelFee"`
	SettlementNote string          `json:"settlementNote"`
	Events         []Event         `json:"events"`
	CreatedAt      string          `json:"createdAt"`
	UpdatedAt      string          `json:"updatedAt"`
}

type App struct {
	mu       sync.Mutex
	dataPath string
	data     StoreData
}

type CreateOrderRequest struct {
	ClientName   string          `json:"clientName"`
	EventName    string          `json:"eventName"`
	StartDate    string          `json:"startDate"`
	EndDate      string          `json:"endDate"`
	Deposit      float64         `json:"deposit"`
	TransportFee float64         `json:"transportFee"`
	SetupFee     float64         `json:"setupFee"`
	Discount     float64         `json:"discount"`
	Lines        []EquipmentLine `json:"lines"`
}

type ReturnRequest struct {
	DamagedItems []EquipmentLine `json:"damagedItems"`
	ActualReturn string          `json:"actualReturn"`
	Note         string          `json:"note"`
}

type SettleRequest struct {
	Note string `json:"note"`
}

type CancelRequest struct {
	Reason string  `json:"reason"`
	Fee    float64 `json:"fee"`
}

type Dashboard struct {
	ActiveOrders int     `json:"activeOrders"`
	ToSettle     int     `json:"toSettle"`
	MonthlyDue   float64 `json:"monthlyDue"`
	DepositHeld  float64 `json:"depositHeld"`
}

type Overview struct {
	Inventory []Equipment `json:"inventory"`
	Orders    []Order     `json:"orders"`
	Dashboard Dashboard   `json:"dashboard"`
}

type ExportRequest struct {
	StartDate string `json:"startDate"`
	EndDate   string `json:"endDate"`
	Status    string `json:"status"`
}

type ExportHistoryEntry struct {
	ExportedAt  string `json:"exportedAt"`
	StartDate   string `json:"startDate"`
	EndDate     string `json:"endDate"`
	Status      string `json:"status"`
	RecordCount int    `json:"recordCount"`
}

type ExportState struct {
	IsExporting   bool                 `json:"isExporting"`
	RecentExports []ExportHistoryEntry `json:"recentExports"`
}

type StoreData struct {
	NextID      int         `json:"nextId"`
	Inventory   []Equipment `json:"inventory"`
	Orders      []Order     `json:"orders"`
	ExportState ExportState `json:"exportState"`
}

func main() {
	initLog()
	frontendDir := filepath.Join(baseDir, "..", "frontend")
	log.Printf("baseDir: %s", baseDir)
	log.Printf("frontendDir: %s", frontendDir)
	log.Printf("frontendDir exists: %v", dirExists(frontendDir))
	app, err := NewApp()
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/overview", app.handleOverview)
	mux.HandleFunc("/api/orders", app.handleOrders)
	mux.HandleFunc("/api/orders/", app.handleOrderAction)
	mux.HandleFunc("/api/export/orders", app.handleExportOrders)
	mux.HandleFunc("/api/export/history", app.handleExportHistory)
	mux.Handle("/", http.FileServer(http.Dir(frontendDir)))
	log.Printf("stage-rent listening on http://%s", listenAddr)
	if err := http.ListenAndServe(listenAddr, mux); err != nil {
		_ = os.WriteFile("backend-fatal.log", []byte(err.Error()), 0644)
		log.Fatal(err)
	}
}

func dirExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func initLog() {
	file, err := os.OpenFile(filepath.Join(baseDir, "backend.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	log.SetOutput(io.MultiWriter(file, os.Stderr))
}

func detectBaseDir() string {
	wd, err := os.Getwd()
	if err == nil {
		if filepath.Base(wd) == "backend" {
			return wd
		}
		backendPath := filepath.Join(wd, "backend")
		if _, err := os.Stat(backendPath); err == nil {
			return backendPath
		}
	}
	exePath, err := os.Executable()
	if err == nil {
		return filepath.Dir(exePath)
	}
	return "."
}

func NewApp() (*App, error) {
	path := filepath.Join(baseDir, "stage_rent_data.json")
	app := &App{dataPath: path}
	if err := app.load(); err != nil {
		return nil, err
	}
	return app, nil
}

func (a *App) load() error {
	bytes, err := os.ReadFile(a.dataPath)
	if errors.Is(err, os.ErrNotExist) {
		a.data = seedData()
		return a.saveLocked()
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(bytes, &a.data); err != nil {
		return err
	}
	if a.data.NextID == 0 {
		a.data.NextID = len(a.data.Orders) + 1
	}
	return nil
}

func (a *App) saveLocked() error {
	bytes, err := json.MarshalIndent(a.data, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(a.dataPath, bytes, 0644)
}

func seedData() StoreData {
	now := time.Now().Format(time.RFC3339)
	return StoreData{
		NextID: 3,
		Inventory: []Equipment{
			{ID: "truss-01", Name: "铝合金灯架套装", Stock: 18, Available: 16, DailyRate: 320, ReplacementFee: 1800},
			{ID: "beam-01", Name: "光束灯", Stock: 30, Available: 26, DailyRate: 180, ReplacementFee: 2600},
			{ID: "audio-01", Name: "线阵音响", Stock: 12, Available: 10, DailyRate: 450, ReplacementFee: 5200},
			{ID: "led-01", Name: "LED 屏模块", Stock: 60, Available: 52, DailyRate: 90, ReplacementFee: 900},
		},
		Orders: []Order{
			{
				ID: "SR-0001", ClientName: "青橙会展", EventName: "新品发布会", StartDate: todayPlus(1), EndDate: todayPlus(3),
				Status: StatusOutbound, Deposit: 6000, TransportFee: 800, SetupFee: 1500, Discount: 300,
				Lines:     []EquipmentLine{{EquipmentID: "truss-01", Quantity: 2}, {EquipmentID: "beam-01", Quantity: 4}},
				CreatedAt: now, UpdatedAt: now,
				Events: []Event{{At: now, Action: "创建订单", Note: "客户已支付押金"}, {At: now, Action: "确认出库", Note: "设备已锁定库存"}},
			},
			{
				ID: "SR-0002", ClientName: "南桥剧场", EventName: "小剧场巡演", StartDate: todayPlus(-4), EndDate: todayPlus(-2),
				Status: StatusReturned, Deposit: 9000, TransportFee: 1200, SetupFee: 2600, Discount: 0,
				Lines:     []EquipmentLine{{EquipmentID: "audio-01", Quantity: 2}, {EquipmentID: "led-01", Quantity: 8}},
				DamageFee: 900, OverdueFee: 0, CreatedAt: now, UpdatedAt: now,
				Events: []Event{{At: now, Action: "创建订单", Note: "巡演设备租赁"}, {At: now, Action: "确认出库", Note: "现场已签收"}, {At: now, Action: "归还登记", Note: "1 块 LED 屏模块破损"}},
			},
		},
		ExportState: ExportState{
			IsExporting:   false,
			RecentExports: []ExportHistoryEntry{},
		},
	}
}

func todayPlus(days int) string {
	return time.Now().AddDate(0, 0, days).Format("2006-01-02")
}

func (a *App) handleOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.recalculateAllLocked()
	writeJSON(w, Overview{Inventory: a.data.Inventory, Orders: sortedOrders(a.data.Orders), Dashboard: a.dashboardLocked()})
}

func (a *App) handleOrders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var req CreateOrderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	order, err := a.createOrderLocked(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, order)
}

func (a *App) handleOrderAction(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/orders/"), "/")
	if len(parts) != 2 {
		writeError(w, http.StatusNotFound, "订单操作不存在")
		return
	}
	id, action := parts[0], parts[1]
	a.mu.Lock()
	defer a.mu.Unlock()
	index := a.findOrderIndexLocked(id)
	if index < 0 {
		writeError(w, http.StatusNotFound, "订单不存在")
		return
	}
	var err error
	switch action {
	case "outbound":
		err = a.outboundLocked(index)
	case "return":
		var req ReturnRequest
		if decodeErr := json.NewDecoder(r.Body).Decode(&req); decodeErr != nil {
			writeError(w, http.StatusBadRequest, "请求格式不正确")
			return
		}
		err = a.returnLocked(index, req)
	case "settle":
		var req SettleRequest
		if decodeErr := json.NewDecoder(r.Body).Decode(&req); decodeErr != nil {
			writeError(w, http.StatusBadRequest, "请求格式不正确")
			return
		}
		err = a.settleLocked(index, req)
	case "cancel":
		var req CancelRequest
		if decodeErr := json.NewDecoder(r.Body).Decode(&req); decodeErr != nil {
			writeError(w, http.StatusBadRequest, "请求格式不正确")
			return
		}
		err = a.cancelLocked(index, req)
	default:
		writeError(w, http.StatusNotFound, "订单操作不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, a.data.Orders[index])
}

func (a *App) createOrderLocked(req CreateOrderRequest) (Order, error) {
	if strings.TrimSpace(req.ClientName) == "" || strings.TrimSpace(req.EventName) == "" {
		return Order{}, errors.New("客户和活动名称不能为空")
	}
	if _, err := rentalDays(req.StartDate, req.EndDate); err != nil {
		return Order{}, err
	}
	if len(req.Lines) == 0 {
		return Order{}, errors.New("至少选择一种设备")
	}
	if req.Deposit < 0 || req.TransportFee < 0 || req.SetupFee < 0 || req.Discount < 0 {
		return Order{}, errors.New("金额不能为负数")
	}
	for _, line := range req.Lines {
		if line.Quantity <= 0 {
			return Order{}, errors.New("设备数量必须大于 0")
		}
		eq := a.findEquipmentLocked(line.EquipmentID)
		if eq == nil {
			return Order{}, fmt.Errorf("设备 %s 不存在", line.EquipmentID)
		}
		if eq.Available < line.Quantity {
			return Order{}, fmt.Errorf("%s 可用库存不足", eq.Name)
		}
	}
	now := time.Now().Format(time.RFC3339)
	order := Order{
		ID: fmt.Sprintf("SR-%04d", a.data.NextID), ClientName: strings.TrimSpace(req.ClientName), EventName: strings.TrimSpace(req.EventName),
		StartDate: req.StartDate, EndDate: req.EndDate, Status: StatusReserved, Deposit: round(req.Deposit), TransportFee: round(req.TransportFee),
		SetupFee: round(req.SetupFee), Discount: round(req.Discount), Lines: normalizeLines(req.Lines), CreatedAt: now, UpdatedAt: now,
		Events: []Event{{At: now, Action: "创建订单", Note: "订单待出库，库存尚未扣减"}},
	}
	a.data.NextID++
	a.recalculateOrderLocked(&order)
	a.data.Orders = append(a.data.Orders, order)
	if err := a.saveLocked(); err != nil {
		return Order{}, err
	}
	return order, nil
}

func (a *App) outboundLocked(index int) error {
	order := &a.data.Orders[index]
	if order.Status != StatusReserved {
		return errors.New("只有待出库订单可以确认出库")
	}
	for _, line := range order.Lines {
		eq := a.findEquipmentLocked(line.EquipmentID)
		if eq == nil || eq.Available < line.Quantity {
			return errors.New("库存不足，不能出库")
		}
	}
	for _, line := range order.Lines {
		eq := a.findEquipmentLocked(line.EquipmentID)
		eq.Available -= line.Quantity
	}
	a.updateStatusLocked(order, StatusOutbound, "确认出库", "设备已锁定库存")
	return a.saveLocked()
}

func (a *App) returnLocked(index int, req ReturnRequest) error {
	order := &a.data.Orders[index]
	if order.Status != StatusOutbound {
		return errors.New("只有已出库订单可以登记归还")
	}
	damageFee := 0.0
	for _, damaged := range normalizeLines(req.DamagedItems) {
		if damaged.Quantity < 0 {
			return errors.New("损坏数量不能为负数")
		}
		orderedQty := lineQuantity(order.Lines, damaged.EquipmentID)
		if orderedQty == 0 || damaged.Quantity > orderedQty {
			return errors.New("损坏数量不能超过订单设备数量")
		}
		eq := a.findEquipmentLocked(damaged.EquipmentID)
		if eq == nil {
			return errors.New("损坏设备不存在")
		}
		damageFee += float64(damaged.Quantity) * eq.ReplacementFee
	}
	for _, line := range order.Lines {
		eq := a.findEquipmentLocked(line.EquipmentID)
		if eq != nil {
			eq.Available += line.Quantity
			if eq.Available > eq.Stock {
				eq.Available = eq.Stock
			}
		}
	}
	order.DamageFee = round(damageFee)
	order.OverdueFee = round(a.calculateOverdueLocked(order, req.ActualReturn))
	note := strings.TrimSpace(req.Note)
	if note == "" {
		note = "设备已归还，库存已恢复"
	}
	a.updateStatusLocked(order, StatusReturned, "归还登记", note)
	a.recalculateOrderLocked(order)
	return a.saveLocked()
}

func (a *App) settleLocked(index int, req SettleRequest) error {
	order := &a.data.Orders[index]
	if order.Status != StatusReturned {
		return errors.New("只有已归还订单可以结算")
	}
	order.SettlementNote = strings.TrimSpace(req.Note)
	a.recalculateOrderLocked(order)
	a.updateStatusLocked(order, StatusSettled, "完成结算", "已计算应收和押金退还")
	return a.saveLocked()
}

func (a *App) cancelLocked(index int, req CancelRequest) error {
	order := &a.data.Orders[index]
	if order.Status == StatusSettled || order.Status == StatusCanceled {
		return errors.New("已结算或已取消订单不能再次取消")
	}
	if req.Fee < 0 || req.Fee > order.Deposit {
		return errors.New("取消费不能为负，也不能超过押金")
	}
	if order.Status == StatusOutbound {
		for _, line := range order.Lines {
			eq := a.findEquipmentLocked(line.EquipmentID)
			if eq != nil {
				eq.Available += line.Quantity
				if eq.Available > eq.Stock {
					eq.Available = eq.Stock
				}
			}
		}
	}
	order.CancelFee = round(req.Fee)
	order.RefundAmount = round(order.Deposit - order.CancelFee)
	order.PayableAmount = order.CancelFee
	note := strings.TrimSpace(req.Reason)
	if note == "" {
		note = "客户取消，库存已回滚"
	}
	a.updateStatusLocked(order, StatusCanceled, "取消订单", note)
	return a.saveLocked()
}

func (a *App) recalculateAllLocked() {
	for i := range a.data.Orders {
		a.recalculateOrderLocked(&a.data.Orders[i])
	}
}

func (a *App) recalculateOrderLocked(order *Order) {
	days, err := rentalDays(order.StartDate, order.EndDate)
	if err != nil {
		days = 1
	}
	rent := 0.0
	for _, line := range order.Lines {
		eq := a.findEquipmentLocked(line.EquipmentID)
		if eq != nil {
			rent += eq.DailyRate * float64(line.Quantity) * float64(days)
		}
	}
	subtotal := rent + order.TransportFee + order.SetupFee + order.DamageFee + order.OverdueFee - order.Discount
	if subtotal < 0 {
		subtotal = 0
	}
	order.Charges = []ChargeLine{
		{Label: "设备租金", Amount: round(rent)},
		{Label: "运输费", Amount: round(order.TransportFee)},
		{Label: "搭建费", Amount: round(order.SetupFee)},
		{Label: "损耗扣款", Amount: round(order.DamageFee)},
		{Label: "逾期费", Amount: round(order.OverdueFee)},
		{Label: "优惠减免", Amount: -round(order.Discount)},
	}
	if order.Status == StatusCanceled {
		order.PayableAmount = order.CancelFee
		order.RefundAmount = round(order.Deposit - order.CancelFee)
		return
	}
	order.PayableAmount = round(subtotal)
	if order.Status == StatusSettled || order.Status == StatusReturned {
		order.RefundAmount = round(order.Deposit - order.PayableAmount)
		if order.RefundAmount < 0 {
			order.RefundAmount = 0
		}
	}
}

func (a *App) calculateOverdueLocked(order *Order, actualReturn string) float64 {
	if actualReturn == "" {
		actualReturn = time.Now().Format("2006-01-02")
	}
	end, err1 := time.Parse("2006-01-02", order.EndDate)
	actual, err2 := time.Parse("2006-01-02", actualReturn)
	if err1 != nil || err2 != nil || !actual.After(end) {
		return 0
	}
	days := int(actual.Sub(end).Hours() / 24)
	baseDaily := 0.0
	for _, line := range order.Lines {
		eq := a.findEquipmentLocked(line.EquipmentID)
		if eq != nil {
			baseDaily += eq.DailyRate * float64(line.Quantity)
		}
	}
	return baseDaily * float64(days) * 1.2
}

func (a *App) dashboardLocked() Dashboard {
	var d Dashboard
	for _, order := range a.data.Orders {
		switch order.Status {
		case StatusReserved, StatusOutbound:
			d.ActiveOrders++
			d.DepositHeld += order.Deposit
		case StatusReturned:
			d.ToSettle++
			d.MonthlyDue += order.PayableAmount
		case StatusSettled:
			d.MonthlyDue += order.PayableAmount
		}
	}
	d.MonthlyDue = round(d.MonthlyDue)
	d.DepositHeld = round(d.DepositHeld)
	return d
}

func (a *App) findEquipmentLocked(id string) *Equipment {
	for i := range a.data.Inventory {
		if a.data.Inventory[i].ID == id {
			return &a.data.Inventory[i]
		}
	}
	return nil
}

func (a *App) findOrderIndexLocked(id string) int {
	for i := range a.data.Orders {
		if a.data.Orders[i].ID == id {
			return i
		}
	}
	return -1
}

func (a *App) updateStatusLocked(order *Order, status OrderStatus, action, note string) {
	order.Status = status
	order.UpdatedAt = time.Now().Format(time.RFC3339)
	order.Events = append(order.Events, Event{At: order.UpdatedAt, Action: action, Note: note})
}

func rentalDays(startDate, endDate string) (int, error) {
	start, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return 0, errors.New("开始日期格式不正确")
	}
	end, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return 0, errors.New("结束日期格式不正确")
	}
	if end.Before(start) {
		return 0, errors.New("结束日期不能早于开始日期")
	}
	return int(end.Sub(start).Hours()/24) + 1, nil
}

func normalizeLines(lines []EquipmentLine) []EquipmentLine {
	merged := map[string]int{}
	for _, line := range lines {
		if line.Quantity > 0 {
			merged[line.EquipmentID] += line.Quantity
		}
	}
	out := make([]EquipmentLine, 0, len(merged))
	for id, qty := range merged {
		out = append(out, EquipmentLine{EquipmentID: id, Quantity: qty})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EquipmentID < out[j].EquipmentID })
	return out
}

func lineQuantity(lines []EquipmentLine, id string) int {
	for _, line := range lines {
		if line.EquipmentID == id {
			return line.Quantity
		}
	}
	return 0
}

func sortedOrders(orders []Order) []Order {
	copied := append([]Order(nil), orders...)
	sort.Slice(copied, func(i, j int) bool { return copied[i].ID > copied[j].ID })
	return copied
}

func round(v float64) float64 {
	return math.Round(v*100) / 100
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func parseAmount(value string) float64 {
	amount, _ := strconv.ParseFloat(value, 64)
	return amount
}

var _ = parseAmount

func (a *App) handleExportOrders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	a.mu.Lock()
	if a.data.ExportState.IsExporting {
		a.mu.Unlock()
		writeError(w, http.StatusConflict, "正在生成")
		return
	}
	a.data.ExportState.IsExporting = true
	if err := a.saveLocked(); err != nil {
		a.data.ExportState.IsExporting = false
		a.mu.Unlock()
		writeError(w, http.StatusInternalServerError, "保存状态失败")
		return
	}
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		a.data.ExportState.IsExporting = false
		_ = a.saveLocked()
		a.mu.Unlock()
	}()

	var req ExportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}

	if _, err := time.Parse("2006-01-02", req.StartDate); err != nil {
		writeError(w, http.StatusBadRequest, "开始日期格式不正确")
		return
	}
	if _, err := time.Parse("2006-01-02", req.EndDate); err != nil {
		writeError(w, http.StatusBadRequest, "结束日期格式不正确")
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.recalculateAllLocked()

	filtered := a.filterOrdersForExportLocked(req.StartDate, req.EndDate, req.Status)

	var diffNote string
	if len(filtered) > 0 {
		exportTotal := a.calculateExportTotalLocked(filtered)
		dashboardTotal := a.calculateDashboardTotalForRangeLocked(req.StartDate, req.EndDate)
		if round(exportTotal) != round(dashboardTotal) {
			diffNote = a.buildDiffNoteLocked(exportTotal, dashboardTotal, req.Status, filtered)
		}
	}

	csvContent := a.generateCSVLocked(filtered, diffNote)

	a.addExportHistoryLocked(req, len(filtered))
	_ = a.saveLocked()

	filename := fmt.Sprintf("订单导出_%s_%s.csv", req.StartDate, req.EndDate)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8-sig")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s", filename))
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	_, _ = w.Write([]byte(csvContent))
}

func (a *App) handleExportHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	writeJSON(w, map[string]interface{}{
		"isExporting":   a.data.ExportState.IsExporting,
		"recentExports": a.data.ExportState.RecentExports,
	})
}

func (a *App) filterOrdersForExportLocked(startDate, endDate, statusFilter string) []Order {
	start, _ := time.Parse("2006-01-02", startDate)
	end, _ := time.Parse("2006-01-02", endDate)
	end = end.Add(24 * time.Hour).Add(-time.Second)

	var filtered []Order
	for _, order := range a.data.Orders {
		orderStart, _ := time.Parse("2006-01-02", order.StartDate)
		orderEnd, _ := time.Parse("2006-01-02", order.EndDate)

		if orderEnd.Before(start) || orderStart.After(end) {
			continue
		}
		if statusFilter != "" && string(order.Status) != statusFilter {
			continue
		}
		filtered = append(filtered, order)
	}

	sort.Slice(filtered, func(i, j int) bool {
		return filtered[i].ID < filtered[j].ID
	})
	return filtered
}

func (a *App) calculateExportTotalLocked(orders []Order) float64 {
	total := 0.0
	for _, order := range orders {
		total += order.PayableAmount
	}
	return round(total)
}

func (a *App) calculateDashboardTotalForRangeLocked(startDate, endDate string) float64 {
	start, _ := time.Parse("2006-01-02", startDate)
	end, _ := time.Parse("2006-01-02", endDate)
	end = end.Add(24 * time.Hour).Add(-time.Second)

	total := 0.0
	for _, order := range a.data.Orders {
		orderStart, _ := time.Parse("2006-01-02", order.StartDate)
		orderEnd, _ := time.Parse("2006-01-02", order.EndDate)

		if orderEnd.Before(start) || orderStart.After(end) {
			continue
		}
		if order.Status == StatusReturned || order.Status == StatusSettled {
			total += order.PayableAmount
		}
	}
	return round(total)
}

func (a *App) buildDiffNoteLocked(exportTotal, dashboardTotal float64, statusFilter string, filtered []Order) string {
	inDashboardStatusCount := 0
	outDashboardStatusCount := 0
	outDashboardTotal := 0.0
	inDashboardTotal := 0.0

	for _, order := range filtered {
		if order.Status == StatusReturned || order.Status == StatusSettled {
			inDashboardStatusCount++
			inDashboardTotal += order.PayableAmount
		} else {
			outDashboardStatusCount++
			outDashboardTotal += order.PayableAmount
		}
	}

	baseNote := fmt.Sprintf("差异说明：导出合计 %.2f，统计页同时间范围应收合计 %.2f，差异 %.2f。",
		exportTotal, dashboardTotal, round(exportTotal-dashboardTotal))

	if statusFilter == "" {
		baseNote += fmt.Sprintf("统计页口径：仅统计待结算/已结算订单（共 %d 单，合计 %.2f）。", inDashboardStatusCount, round(inDashboardTotal))
		if outDashboardStatusCount > 0 {
			outStatuses := a.collectNonDashboardStatuses(filtered)
			baseNote += fmt.Sprintf("导出额外包含 %d 单非统计口径订单（%s），合计 %.2f。",
				outDashboardStatusCount, outStatuses, round(outDashboardTotal))
		}
	} else {
		statusLabel := statusTextMap(OrderStatus(statusFilter))
		if statusFilter == string(StatusReturned) || statusFilter == string(StatusSettled) {
			baseNote += fmt.Sprintf("统计页口径：仅统计待结算/已结算订单。当前已筛选为「%s」状态（%d 单，合计 %.2f）。",
				statusLabel, len(filtered), round(exportTotal))
		} else {
			baseNote += fmt.Sprintf("统计页口径：仅统计待结算/已结算订单。当前筛选为「%s」状态（%d 单，合计 %.2f），不在统计页应收口径内。",
				statusLabel, len(filtered), round(exportTotal))
		}
	}

	return baseNote
}

func (a *App) collectNonDashboardStatuses(orders []Order) string {
	statusSet := make(map[string]int)
	for _, order := range orders {
		if order.Status != StatusReturned && order.Status != StatusSettled {
			label := statusTextMap(order.Status)
			statusSet[label]++
		}
	}
	parts := []string{}
	for label, count := range statusSet {
		parts = append(parts, fmt.Sprintf("%s %d 单", label, count))
	}
	sort.Strings(parts)
	return strings.Join(parts, "、")
}

func (a *App) generateCSVLocked(orders []Order, diffNote string) string {
	headers := []string{
		"订单号", "客户名称", "活动名称", "设备清单",
		"设备租金", "运输费", "搭建费", "损耗扣款", "逾期费", "优惠减免",
		"应收金额", "实收金额", "押金", "状态", "结算时间",
	}

	var rows [][]string
	rows = append(rows, headers)

	for _, order := range orders {
		equipList := a.buildEquipmentListLocked(order.Lines)

		rentAmount := 0.0
		transportFee := order.TransportFee
		setupFee := order.SetupFee
		damageFee := order.DamageFee
		overdueFee := order.OverdueFee
		discount := -order.Discount

		for _, charge := range order.Charges {
			switch charge.Label {
			case "设备租金":
				rentAmount = charge.Amount
			}
		}

		statusText := statusTextMap(order.Status)
		settlementTime := a.getSettlementTime(order)
		paidAmount := order.PayableAmount

		row := []string{
			order.ID,
			order.ClientName,
			order.EventName,
			equipList,
			fmt.Sprintf("%.2f", rentAmount),
			fmt.Sprintf("%.2f", transportFee),
			fmt.Sprintf("%.2f", setupFee),
			fmt.Sprintf("%.2f", damageFee),
			fmt.Sprintf("%.2f", overdueFee),
			fmt.Sprintf("%.2f", discount),
			fmt.Sprintf("%.2f", order.PayableAmount),
			fmt.Sprintf("%.2f", paidAmount),
			fmt.Sprintf("%.2f", order.Deposit),
			statusText,
			settlementTime,
		}
		rows = append(rows, row)
	}

	exportTotal := 0.0
	for _, order := range orders {
		exportTotal += order.PayableAmount
	}
	if len(orders) > 0 {
		rows = append(rows, []string{})
		sumRow := make([]string, len(headers))
		sumRow[0] = "合计"
		sumRow[10] = fmt.Sprintf("%.2f", round(exportTotal))
		sumRow[11] = fmt.Sprintf("%.2f", round(exportTotal))
		rows = append(rows, sumRow)
	}

	if diffNote != "" {
		rows = append(rows, []string{})
		noteRow := make([]string, len(headers))
		noteRow[0] = diffNote
		rows = append(rows, noteRow)
	}

	var csvBuilder strings.Builder
	for _, row := range rows {
		for i, cell := range row {
			if i > 0 {
				csvBuilder.WriteString(",")
			}
			csvBuilder.WriteString(escapeCSV(cell))
		}
		csvBuilder.WriteString("\n")
	}

	return csvBuilder.String()
}

func (a *App) buildEquipmentListLocked(lines []EquipmentLine) string {
	var parts []string
	for _, line := range lines {
		eq := a.findEquipmentLocked(line.EquipmentID)
		name := line.EquipmentID
		if eq != nil {
			name = eq.Name
		}
		parts = append(parts, fmt.Sprintf("%s×%d", name, line.Quantity))
	}
	return strings.Join(parts, "; ")
}

func (a *App) getSettlementTime(order Order) string {
	if order.Status == StatusSettled {
		for i := len(order.Events) - 1; i >= 0; i-- {
			if order.Events[i].Action == "完成结算" {
				return order.Events[i].At
			}
		}
		return order.UpdatedAt
	}
	return ""
}

func (a *App) addExportHistoryLocked(req ExportRequest, recordCount int) {
	entry := ExportHistoryEntry{
		ExportedAt:  time.Now().Format(time.RFC3339),
		StartDate:   req.StartDate,
		EndDate:     req.EndDate,
		Status:      req.Status,
		RecordCount: recordCount,
	}

	history := a.data.ExportState.RecentExports
	history = append([]ExportHistoryEntry{entry}, history...)
	if len(history) > 5 {
		history = history[:5]
	}
	a.data.ExportState.RecentExports = history
}

func statusTextMap(status OrderStatus) string {
	switch status {
	case StatusReserved:
		return "待出库"
	case StatusOutbound:
		return "已出库"
	case StatusReturned:
		return "待结算"
	case StatusSettled:
		return "已结算"
	case StatusCanceled:
		return "已取消"
	default:
		return string(status)
	}
}

func escapeCSV(s string) string {
	if strings.ContainsAny(s, ",\"\n\r") {
		s = strings.ReplaceAll(s, "\"", "\"\"")
		return "\"" + s + "\""
	}
	return s
}
