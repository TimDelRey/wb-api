// Package webui is the minimal HTML status/log viewer the assignment asks
// for: a page showing when the last pass ran, how many items were
// updated and what failed, with two tabs (status / logs), search, a
// sync-mode toggle, and the self-check button.
package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"wbstocks/internal/config"
	"wbstocks/internal/queue"
	"wbstocks/internal/syncengine"
)

// Provider is everything the UI needs from the running engine. Keeping it
// as a narrow interface (rather than depending on *syncengine.Engine
// directly) lets these handlers be tested without a real WB backend.
type Provider interface {
	Status() syncengine.Status
	Items() []queue.Item
	SelfCheck(ctx context.Context) []syncengine.CheckResult
	SetSyncMode(mode config.SyncMode) error
}

// Handler serves the whole UI.
type Handler struct {
	p       Provider
	logPath string
	mux     *http.ServeMux
}

// New builds a Handler. logPath is read fresh on every /logs request (it
// may rotate underneath this process).
func New(p Provider, logPath string) *Handler {
	h := &Handler{p: p, logPath: logPath, mux: http.NewServeMux()}
	h.mux.HandleFunc("/", h.handleRoot)
	h.mux.HandleFunc("/status", h.handleStatus)
	h.mux.HandleFunc("/status/mode", h.handleSetMode)
	h.mux.HandleFunc("/status/live", h.handleLive)
	h.mux.HandleFunc("/status/selfcheck", h.handleSelfCheck)
	h.mux.HandleFunc("/logs", h.handleLogs)
	return h
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

func (h *Handler) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/status", http.StatusSeeOther)
}

type statusPageData struct {
	Status         syncengine.Status
	Items          []queue.Item
	AttentionItems []queue.Item
	Query          string
	SelfCheck      []syncengine.CheckResult
	HasSelfCheck   bool
}

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	h.renderStatus(w, q, nil, false)
}

func (h *Handler) renderStatus(w http.ResponseWriter, query string, selfCheck []syncengine.CheckResult, hasSelfCheck bool) {
	st := h.p.Status()
	all := h.p.Items()

	var visible, attention []queue.Item
	needle := strings.ToLower(query)
	for _, it := range all {
		if it.Attention {
			attention = append(attention, it)
		}
		if needle == "" || strings.Contains(strings.ToLower(it.Barcode), needle) {
			if !it.Attention {
				visible = append(visible, it)
			}
		}
	}
	sort.Slice(visible, func(i, j int) bool {
		if visible[i].Priority != visible[j].Priority {
			return visible[i].Priority < visible[j].Priority
		}
		if visible[i].Barcode != visible[j].Barcode {
			return visible[i].Barcode < visible[j].Barcode
		}
		return visible[i].Warehouse < visible[j].Warehouse
	})
	sort.Slice(attention, func(i, j int) bool {
		if attention[i].Barcode != attention[j].Barcode {
			return attention[i].Barcode < attention[j].Barcode
		}
		return attention[i].Warehouse < attention[j].Warehouse
	})

	data := statusPageData{
		Status:         st,
		Items:          visible,
		AttentionItems: attention,
		Query:          query,
		SelfCheck:      selfCheck,
		HasSelfCheck:   hasSelfCheck,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := statusTmpl.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// handleLive serves the small JSON document the status page polls every
// second: server clock, schedule of the next CSV read and the live
// priority counters. Times are unix-ms so the browser never has to parse
// the server's time zone, and serverNowMs lets it correct for clock skew.
func (h *Handler) handleLive(w http.ResponseWriter, r *http.Request) {
	st := h.p.Status()
	ms := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.UnixMilli()
	}
	out := map[string]any{
		"serverNowMs":     time.Now().UnixMilli(),
		"intervalMs":      st.SyncInterval.Milliseconds(),
		"nextTickMs":      ms(st.NextTickAt),
		"lastTickMs":      ms(st.LastTickAt),
		"tickStartedMs":   ms(st.TickStartedAt),
		"tickInProgress":  st.TickInProgress,
		"halted":          st.Halted,
		"total":           st.Counts.Total,
		"priority1":       st.Counts.Priority1,
		"priority2":       st.Counts.Priority2,
		"inFlight":        st.Counts.InFlight,
		"attention":       st.Counts.Attention,
		"perMinute":       st.AchievedPerMinute,
		"paceMs":          st.PaceInterval.Milliseconds(),
		"cooldownUntilMs": ms(st.CooldownUntil),
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(out)
}

func (h *Handler) handleSetMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form: "+err.Error(), http.StatusBadRequest)
		return
	}
	mode := config.SyncMode(r.FormValue("mode"))
	if err := h.p.SetSyncMode(mode); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/status", http.StatusSeeOther)
}

func (h *Handler) handleSelfCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	results := h.p.SelfCheck(ctx)
	h.renderStatus(w, "", results, true)
}

func (h *Handler) handleLogs(w http.ResponseWriter, r *http.Request) {
	const tailBytes = 128 << 10 // last 128 KiB is plenty to see recent exchanges
	tail, err := readTail(h.logPath, tailBytes)
	data := logsPageData{
		LogPath: h.logPath,
		Content: tail,
	}
	if err != nil {
		data.Note = "Файл лога пока не создан — сервис ещё не выполнил ни одного запроса к WB."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := logsTmpl.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

type logsPageData struct {
	LogPath string
	Content string
	Note    string
}

// readTail returns (up to) the last maxBytes of the file at path.
func readTail(path string, maxBytes int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()
	offset := int64(0)
	if size > maxBytes {
		offset = size - maxBytes
	}
	buf := make([]byte, size-offset)
	if _, err := f.ReadAt(buf, offset); err != nil {
		return "", err
	}
	return string(buf), nil
}

func statusLabel(it queue.Item) string {
	switch {
	case it.Attention:
		return "требует внимания"
	case it.InFlight:
		return "отправляется"
	case it.Priority == 2:
		return "синхронизировано"
	case it.LastHTTPStatus != 0:
		return fmt.Sprintf("повтор (HTTP %d)", it.LastHTTPStatus)
	default:
		return "ожидает отправки"
	}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Format("2006-01-02 15:04:05")
}

func formatDuration(d time.Duration) string {
	if d == 0 {
		return "—"
	}
	return d.Round(time.Millisecond).String()
}

var funcMap = template.FuncMap{
	"statusLabel":    statusLabel,
	"formatTime":     formatTime,
	"formatDuration": formatDuration,
}

const layoutCSS = `
body{font-family:system-ui,sans-serif;margin:0;padding:0;background:#f7f7f8;color:#1a1a1a}
header{background:#1a1a2e;color:#fff;padding:12px 20px}
header a{color:#cfd8ff;text-decoration:none;margin-right:16px;font-weight:600}
header a.active{color:#fff;text-decoration:underline}
main{padding:20px;max-width:1100px;margin:0 auto}
table{border-collapse:collapse;width:100%;background:#fff;margin:12px 0}
th,td{border:1px solid #ddd;padding:6px 10px;text-align:left;font-size:14px}
th{background:#eee}
.banner-halt{background:#ffe0e0;border:1px solid #cc0000;color:#660000;padding:10px;margin-bottom:12px;border-radius:4px}
.summary{display:flex;flex-wrap:wrap;gap:16px;margin-bottom:16px}
.summary div{background:#fff;border:1px solid #ddd;border-radius:6px;padding:8px 14px}
.summary b{display:block;font-size:18px}
.summary .lg{display:block}
form.inline{display:inline}
input[type=text]{padding:6px;border:1px solid #ccc;border-radius:4px}
button{padding:6px 12px;border:1px solid #333;background:#fff;border-radius:4px;cursor:pointer}
button:hover{background:#eee}
.ok{color:#116611}
.fail{color:#aa0000}
.live{display:flex;flex-wrap:wrap;gap:16px;align-items:stretch;margin-bottom:16px}
.live>div{background:#fff;border:1px solid #ddd;border-radius:6px;padding:10px 14px}
.live .big{font-size:26px;font-weight:700;font-variant-numeric:tabular-nums}
.bar{height:8px;background:#e5e5ea;border-radius:4px;overflow:hidden;margin-top:6px;width:240px}
.bar>i{display:block;height:100%;width:0;background:#3b6df0}
.reading .bar>i{background:#e08a00}
.lg{font-size:12px;color:#555}
.lg span{display:inline-block;width:10px;height:10px;border-radius:2px;margin:0 4px 0 10px}
#chart{background:#fff;border:1px solid #ddd;border-radius:6px;width:100%;height:150px;display:block}
pre{background:#111;color:#ddd;padding:12px;overflow:auto;max-height:70vh;font-size:12px}
`

var statusTmpl = template.Must(template.New("status").Funcs(funcMap).Parse(`<!DOCTYPE html>
<html lang="ru"><head><meta charset="utf-8"><title>WB остатки — статус</title>
<style>` + layoutCSS + `</style></head><body>
<header>
  <a href="/status" class="active">Остатки и статус</a>
  <a href="/logs">Логи</a>
</header>
<main>
{{if .Status.Halted}}<div class="banner-halt"><b>Синхронизация остановлена.</b> {{.Status.HaltReason}}</div>{{end}}


<div class="live" id="live">
  <div>Время сейчас<br><span class="big" id="clock">--:--:--</span></div>
  <div id="tickbox">Чтение CSV (раз в <span id="intv">—</span>)<br>
    <span class="big" id="countdown">—</span>
    <div class="lg" id="tickstate">ожидание данных…</div>
    <div class="bar"><i id="bar"></i></div>
  </div>
  <div>Приоритет 1 сейчас<br><span class="big" id="p1" style="color:#d33">—</span></div>
  <div>Приоритет 2 сейчас<br><span class="big" id="p2" style="color:#1a8a3a">—</span></div>
  <div>В полёте<br><span class="big" id="inflight">—</span></div>
  <div>Темп отправки<br><span class="big" id="pace">—</span>
    <div class="lg" id="pausestate">&nbsp;</div></div>
</div>
<p class="lg" style="margin:0 0 4px">Динамика очереди (последние ~5 минут)
  <span style="background:#d33"></span>приоритет 1
  <span style="background:#1a8a3a"></span>приоритет 2
  <span style="background:#999;width:2px;height:10px"></span>чтение CSV</p>
<canvas id="chart" width="1100" height="150"></canvas>
<script>
(function(){
  var skew=0, last=null, hist=[], ticks=[], MAXPTS=300;
  var $=function(id){return document.getElementById(id)};
  function pad(n){return (n<10?'0':'')+n}
  function now(){return Date.now()+skew}
  function fmtDur(ms){var s=Math.max(0,Math.round(ms/1000));return s>=60?Math.floor(s/60)+' мин '+(s%60)+' с':s+' с'}
  function draw(){
    var c=$('chart'),g=c.getContext('2d'),W=c.width,H=c.height,L=36,B=16;
    g.clearRect(0,0,W,H);
    if(hist.length<2){g.fillStyle='#888';g.font='13px system-ui';g.fillText('накапливаю точки…',L+10,H/2);return}
    var t1=now(),t0=t1-MAXPTS*1000,max=1;
    hist.forEach(function(p){max=Math.max(max,p.p1,p.p2)});
    var X=function(t){return L+(t-t0)/(t1-t0)*(W-L-6)},Y=function(v){return H-B-v/max*(H-B-8)};
    g.strokeStyle='#eee';g.fillStyle='#888';g.font='11px system-ui';
    [0,.5,1].forEach(function(f){var v=Math.round(max*f),y=Y(v);g.beginPath();g.moveTo(L,y);g.lineTo(W,y);g.stroke();g.fillText(v,2,y+4)});
    g.strokeStyle='#999';g.setLineDash([3,3]);
    ticks.forEach(function(t){if(t<t0)return;g.beginPath();g.moveTo(X(t),4);g.lineTo(X(t),H-B);g.stroke()});
    g.setLineDash([]);
    [['p1','#d33'],['p2','#1a8a3a']].forEach(function(s){
      g.strokeStyle=s[1];g.lineWidth=2;g.beginPath();var f=true;
      hist.forEach(function(p){if(p.t<t0)return;var x=X(p.t),y=Y(p[s[0]]);if(f){g.moveTo(x,y);f=false}else g.lineTo(x,y)});
      g.stroke();
    });
    g.lineWidth=1;
  }
  function render(){
    var d=new Date(now());
    $('clock').textContent=pad(d.getHours())+':'+pad(d.getMinutes())+':'+pad(d.getSeconds());
    if(!last)return;
    $('intv').textContent=fmtDur(last.intervalMs);
    var box=$('tickbox');
    if(last.halted){$('countdown').textContent='остановлен';$('tickstate').textContent='синхронизация остановлена';$('bar').style.width='0';return}
    if(last.tickInProgress){
      box.className='reading';
      $('countdown').textContent='идёт чтение';
      $('tickstate').textContent='проход начался '+fmtDur(now()-last.tickStartedMs)+' назад';
      $('bar').style.width='100%';
    }else if(last.nextTickMs){
      box.className='';
      var left=last.nextTickMs-now();
      $('countdown').textContent=left>0?'через '+fmtDur(left):'сейчас…';
      $('tickstate').textContent='следующее чтение в '+new Date(last.nextTickMs).toLocaleTimeString('ru-RU');
      var frac=last.intervalMs?1-Math.min(1,Math.max(0,left/last.intervalMs)):0;
      $('bar').style.width=(frac*100)+'%';
    }else{$('countdown').textContent='—';$('tickstate').textContent='планировщик ещё не запущен'}
  }
  function renderPace(){
    if(!last)return;
    var perMin=last.paceMs>0?Math.floor(60000/last.paceMs):null;
    $('pace').textContent=perMin===null?'без ограничения':'≤ '+perMin+' / мин';
    var left=last.cooldownUntilMs-now();
    $('pausestate').textContent=left>0?'пауза от WB: ещё '+fmtDur(left):'интервал '+(last.paceMs||0)+' мс, факт '+Math.round(last.perMinute)+' / мин';
  }
  function poll(){
    fetch('/status/live',{cache:'no-store'}).then(function(r){return r.json()}).then(function(j){
      skew=j.serverNowMs-Date.now();
      if(last&&j.tickStartedMs&&j.tickStartedMs!==last.tickStartedMs)ticks.push(j.tickStartedMs);
      if(last&&!last.tickInProgress&&j.lastTickMs&&j.lastTickMs!==last.lastTickMs&&!j.tickInProgress)ticks.push(j.lastTickMs);
      last=j;
      $('p1').textContent=j.priority1;$('p2').textContent=j.priority2;$('inflight').textContent=j.inFlight;
      hist.push({t:j.serverNowMs,p1:j.priority1,p2:j.priority2});
      if(hist.length>MAXPTS)hist.shift();
      if(ticks.length>20)ticks.shift();
      draw();
    }).catch(function(){$('tickstate').textContent='нет связи с сервисом'});
  }
  setInterval(function(){render();renderPace()},250);setInterval(poll,1000);poll();render();
})();
</script>

<div class="summary">
  <div>Последний проход<br><b>{{formatTime .Status.LastTickAt}}</b><span class="lg">длился {{formatDuration .Status.LastTickDuration}}</span></div>
  <div>Всего товаров<br><b>{{.Status.Counts.Total}}</b></div>
  <div>Требует внимания<br><b>{{.Status.Counts.Attention}}</b></div>
  {{range .Status.Warehouses}}<div>Склад «{{.Name}}»<br>{{if .Disabled}}<b class="fail">не найден</b>{{else}}<b>{{.ID}}</b><span class="lg">товаров {{.Counts.Total}}, приоритет 1: {{.Counts.Priority1}}</span>{{end}}</div>
  {{else}}<div>Склад<br><b>{{.Status.WarehouseID}}</b></div>{{end}}
  <div>CSV<br><b>{{.Status.CSVStatus}}</b></div>
  <div>Каталог обновлён<br><b>{{formatTime .Status.CatalogLastRefresh}}</b></div>
</div>

<form class="inline" method="post" action="/status/mode">
  Режим синка:
  <select name="mode">
    <option value="single" {{if eq .Status.SyncMode "single"}}selected{{end}}>поэлементно (по умолчанию)</option>
    <option value="batch" {{if eq .Status.SyncMode "batch"}}selected{{end}}>батчами (резервный)</option>
  </select>
  <button type="submit">Применить</button>
</form>

<form class="inline" method="post" action="/status/selfcheck">
  <button type="submit">Проверка</button>
</form>

{{if .HasSelfCheck}}
<table>
  <tr><th>Проверка</th><th>Результат</th><th>Подробности</th></tr>
  {{range .SelfCheck}}
  <tr><td>{{.Name}}</td><td class="{{if .OK}}ok{{else}}fail{{end}}">{{if .OK}}OK{{else}}ОШИБКА{{end}}</td><td>{{.Detail}}</td></tr>
  {{end}}
</table>
{{end}}

{{if .Status.CSVSkipped}}
<p><b>Пропущенные строки CSV:</b></p>
<table>
  <tr><th>Строка</th><th>Содержимое</th><th>Причина</th></tr>
  {{range .Status.CSVSkipped}}
  <tr><td>{{.Line}}</td><td>{{.Raw}}</td><td>{{.Reason}}</td></tr>
  {{end}}
</table>
{{end}}

{{if .AttentionItems}}
<h3>Требует внимания</h3>
<table>
  <tr><th>Склад</th><th>Баркод</th><th>Требуется</th><th>Причина</th><th>Обновлено</th></tr>
  {{range .AttentionItems}}
  <tr><td>{{.Warehouse}}</td><td>{{.Barcode}}</td><td>{{.Desired}}</td><td>{{.AttentionReason}}</td><td>{{formatTime .UpdatedAt}}</td></tr>
  {{end}}
</table>
{{end}}

<h3>Остатки</h3>
<form method="get" action="/status">
  <input type="text" name="q" placeholder="поиск по баркоду" value="{{.Query}}">
  <button type="submit">Найти</button>
</form>
<table>
  <tr><th>Склад</th><th>Баркод</th><th>chrtId</th><th>Требуется</th><th>Факт у WB</th><th>Статус</th><th>Обновлено</th></tr>
  {{range .Items}}
  <tr>
    <td>{{.Warehouse}}</td>
    <td>{{.Barcode}}</td>
    <td>{{.ChrtID}}</td>
    <td>{{.Desired}}</td>
    <td>{{if .HasActual}}{{.Actual}}{{else}}—{{end}}</td>
    <td>{{statusLabel .}}</td>
    <td>{{formatTime .UpdatedAt}}</td>
  </tr>
  {{end}}
</table>
</main>
</body></html>`))

var logsTmpl = template.Must(template.New("logs").Funcs(funcMap).Parse(`<!DOCTYPE html>
<html lang="ru"><head><meta charset="utf-8"><title>WB остатки — логи</title>
<style>` + layoutCSS + `</style></head><body>
<header>
  <a href="/status">Остатки и статус</a>
  <a href="/logs" class="active">Логи</a>
</header>
<main>
<p>Файл: {{.LogPath}} (показан хвост, последние ~128 КБ)</p>
<form method="get" action="/logs"><button type="submit">Обновить</button></form>
{{if .Note}}<p>{{.Note}}</p>{{end}}
<pre>{{.Content}}</pre>
</main>
</body></html>`))
