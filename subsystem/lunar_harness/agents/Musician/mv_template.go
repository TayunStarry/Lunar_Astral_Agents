package Musician

// mv_template.go 音乐 MV 页面模板：深空月色、歌词卡拉 OK 高亮、分镜按行切换。
//
// 页面脚本做三件事：
//  1. 把音频播放位置映射到歌词行，再按行号找到所属分镜；
//  2. 在分镜之间做多种淡入 / 推拉 / 平移转场，避免硬切；
//  3. 提供可隐藏的「逐句对时」面板，让用户手动修正每句出现与消失的时间。
//
// 时间轴默认来自 ASR 校准后的 data-start / data-end；校准不可用时退回权重估算，
// 页面标注「未校准」；用户调整后覆盖并保存在浏览器本地。

const mvHTMLTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · 音乐 MV</title>
<style>
:root{
  --ink:#f6f2ff;
  --muted:rgba(234,229,255,.72);
  --dim:rgba(234,229,255,.42);
  --accent:#9ed2ff;
  --accent2:#c9a8ff;
  --line:rgba(255,255,255,.14);
}
*{box-sizing:border-box}
html,body{margin:0;height:100%}
body{
  background:#05060d;
  color:var(--ink);
  font-family:"PingFang SC","Hiragino Sans GB","Microsoft YaHei",system-ui,-apple-system,sans-serif;
  overflow:hidden;
}
#mv-shots{position:fixed;inset:0;background:radial-gradient(120% 90% at 50% 20%,#101a33 0%,#070912 58%,#030409 100%)}
.mv-shot{
  position:absolute;inset:0;margin:0;opacity:0;
  transform:scale(1.07);
  filter:blur(7px) saturate(.9) brightness(.92);
  transition:opacity .62s ease, transform 1.5s cubic-bezier(.22,.61,.36,1), filter 1.1s ease;
  will-change:opacity,transform,filter;
}
.mv-shot.v0{transform-origin:left center}
.mv-shot.v1{transform-origin:right center}
.mv-shot.v2{transform-origin:center center}
.mv-shot.is-active{opacity:1;transform:scale(1);filter:blur(0) saturate(1.02) brightness(1);animation:mvInLeft .95s cubic-bezier(.22,.61,.36,1) both}
.mv-shot.v1.is-active{animation-name:mvInRight}
.mv-shot.v2.is-active{animation-name:mvInZoom}
@keyframes mvInLeft{from{clip-path:inset(0 0 0 16%)}to{clip-path:inset(0)}}
@keyframes mvInRight{from{clip-path:inset(0 16% 0 0)}to{clip-path:inset(0)}}
@keyframes mvInZoom{from{clip-path:inset(6% 6% 6% 6%)}to{clip-path:inset(0)}}
.mv-shot.is-active img{animation:mvDriftA 24s ease-in-out both}
.mv-shot.v1.is-active img{animation-name:mvDriftB}
.mv-shot.v2.is-active img{animation-name:mvDriftC}
.mv-shot img{width:100%;height:100%;object-fit:cover;display:block;filter:saturate(.95) contrast(1.05)}
@keyframes mvDriftA{from{transform:scale(1.01) translateX(-1.2%)}to{transform:scale(1.075) translateX(1.2%)}}
@keyframes mvDriftB{from{transform:scale(1.06) translateY(1%)}to{transform:scale(1.01) translateY(-1.2%)}}
@keyframes mvDriftC{from{transform:scale(1.02) rotate(.4deg)}to{transform:scale(1.08) rotate(-.4deg)}}
#mv-vignette{
  position:fixed;inset:0;pointer-events:none;
  background:
    linear-gradient(180deg,rgba(3,4,9,.72) 0%,rgba(3,4,9,0) 28%,rgba(3,4,9,0) 46%,rgba(3,4,9,.86) 100%),
    radial-gradient(92% 72% at 50% 50%,rgba(0,0,0,0) 38%,rgba(0,0,0,.55) 100%);
}
body::after{
  content:"";position:fixed;inset:0;pointer-events:none;opacity:.045;
  background-image:radial-gradient(rgba(255,255,255,.9) .5px,transparent .6px);
  background-size:3px 3px;
}
#mv-head{position:fixed;left:0;top:0;padding:5vh 5vw;max-width:min(720px,58vw);pointer-events:none}
.mv-kicker{display:block;font-size:11px;letter-spacing:.42em;color:var(--accent);margin-bottom:10px}
#mv-head h1{
  margin:0;font-family:"Noto Serif SC","Source Han Serif SC","Songti SC","STSong",serif;
  font-size:clamp(28px,3.8vw,58px);font-weight:600;letter-spacing:.05em;
  text-shadow:0 4px 40px rgba(0,0,0,.75),0 1px 3px #000;
}
#mv-head p{margin:10px 0 0;color:var(--muted);font-size:13px;letter-spacing:.12em;text-shadow:0 2px 12px #000}
#mv-head p.mv-timeline{display:inline-flex;align-items:center;gap:7px;margin-top:12px;font-size:11px;letter-spacing:.18em;color:var(--dim)}
#mv-head p.mv-timeline::before{content:"";width:6px;height:6px;border-radius:50%;background:var(--accent);box-shadow:0 0 9px var(--accent)}
#mv-head p.mv-timeline.is-estimated{color:rgba(255,196,120,.78)}
#mv-head p.mv-timeline.is-estimated::before{background:rgba(255,196,120,.92);box-shadow:0 0 9px rgba(255,196,120,.7)}
#mv-lyrics{
  position:fixed;right:4vw;bottom:20vh;width:min(600px,45vw);max-height:56vh;
  overflow:auto;padding:20px 18px 30px;display:flex;flex-direction:column;gap:8px;
  background:linear-gradient(180deg,rgba(4,6,14,.20),rgba(4,6,14,.74) 22%,rgba(4,6,14,.86));
  border:1px solid rgba(158,210,255,.12);
  border-radius:20px;
  box-shadow:0 20px 60px rgba(0,0,0,.45);
  backdrop-filter:blur(6px);
  scrollbar-width:none;
}
#mv-lyrics::-webkit-scrollbar{display:none}
.mv-line{
  appearance:none;border:0;background:none;text-align:left;color:rgba(246,242,255,.58);
  font:inherit;font-size:clamp(19px,1.55vw,27px);line-height:1.48;font-weight:500;
  padding:7px 16px 7px 18px;border-left:2px solid transparent;border-radius:0 12px 12px 0;
  cursor:pointer;transition:color .38s ease,border-color .38s ease,transform .38s ease,background .38s ease;
  text-shadow:0 2px 10px rgba(0,0,0,.98),0 0 3px rgba(0,0,0,.9);
}
.mv-line:hover{color:var(--muted);background:rgba(255,255,255,.03)}
.mv-line:focus-visible{outline:1px solid var(--accent);outline-offset:4px}
.mv-line.is-active{
  color:#fff;border-left-color:var(--accent);transform:translateX(5px) scale(1.02);
  background:linear-gradient(90deg,rgba(158,210,255,.16),rgba(158,210,255,0));
  text-shadow:0 0 22px rgba(158,210,255,.55),0 2px 12px #000,0 0 4px #000;
}
.mv-tag{display:block;font-size:10px;letter-spacing:.3em;color:var(--accent2);margin-bottom:3px;text-shadow:0 2px 8px #000}
#mv-foot{
  position:fixed;left:0;right:0;bottom:0;padding:16px 5vw 24px;
  background:linear-gradient(180deg,rgba(3,4,9,0),rgba(3,4,9,.72) 40%,rgba(3,4,9,.95));
}
.mv-progress{height:2px;background:var(--line);border-radius:999px;overflow:hidden;margin-bottom:10px}
.mv-progress i{display:block;height:100%;width:0;background:linear-gradient(90deg,var(--accent),var(--accent2));transition:width .2s linear}
.mv-row{display:flex;align-items:center;gap:16px}
#mv-audio{flex:1;min-width:0;width:100%;height:34px;accent-color:var(--accent);opacity:.94}
.mv-clock{font-variant-numeric:tabular-nums;font-size:12px;color:var(--muted);white-space:nowrap}
.mv-note{margin:8px 0 0;font-size:11px;letter-spacing:.08em;color:var(--dim)}

/* ==== 逐句对时面板：默认隐藏，不参与播放布局 ==== */
#mv-tune{
  position:fixed;right:4vw;bottom:calc(20vh - 34px);z-index:14;
  appearance:none;border:1px solid rgba(158,210,255,.25);
  background:rgba(8,12,24,.72);color:var(--muted);
  font:inherit;font-size:11px;letter-spacing:.14em;padding:6px 12px;border-radius:999px;
  cursor:pointer;opacity:.55;transition:opacity .25s ease,background .25s ease;
  backdrop-filter:blur(6px);
}
#mv-tune:hover,#mv-tune:focus-visible{opacity:1;background:rgba(12,18,36,.92);outline:none}
#mv-timing{
  position:fixed;right:4vw;top:12vh;z-index:15;width:min(520px,48vw);max-height:72vh;
  display:none;flex-direction:column;overflow:hidden;
  background:rgba(8,12,24,.94);border:1px solid rgba(158,210,255,.22);border-radius:16px;
  box-shadow:0 24px 80px rgba(0,0,0,.6);backdrop-filter:blur(12px);
}
#mv-timing.is-open{display:flex}
.tune-head{padding:14px 16px 10px;font-size:12px;letter-spacing:.14em;color:var(--accent);
  border-bottom:1px solid rgba(255,255,255,.08)}
.tune-head small{display:block;margin-top:6px;font-size:11px;letter-spacing:.04em;color:var(--dim)}
#mv-timing-rows{overflow:auto;padding:8px 12px;scrollbar-width:thin}
.tune-row{display:grid;grid-template-columns:24px 1fr 74px 74px;gap:8px;align-items:center;padding:6px 4px;border-bottom:1px dashed rgba(255,255,255,.06)}
.tune-row .idx{font-size:10px;color:var(--dim);font-variant-numeric:tabular-nums}
.tune-row .txt{font-size:12px;color:var(--muted);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.tune-row input{
  width:100%;background:rgba(255,255,255,.06);border:1px solid rgba(255,255,255,.12);
  color:var(--ink);font:inherit;font-size:11px;padding:4px 6px;border-radius:6px;
}
.tune-row input:focus{outline:1px solid var(--accent);border-color:var(--accent)}
.tune-actions{display:flex;gap:8px;padding:10px 14px 14px;border-top:1px solid rgba(255,255,255,.08)}
.tune-actions button{
  appearance:none;flex:1;border:1px solid rgba(158,210,255,.28);background:rgba(158,210,255,.1);
  color:var(--ink);font:inherit;font-size:11px;letter-spacing:.1em;padding:7px 10px;border-radius:8px;cursor:pointer;
}
.tune-actions button:hover{background:rgba(158,210,255,.2)}
#mv-timing-reset{color:var(--muted);background:transparent;border-color:rgba(255,255,255,.16)}

#mv-cover{
  position:fixed;inset:0;z-index:20;display:flex;flex-direction:column;
  align-items:center;justify-content:center;gap:16px;text-align:center;padding:8vw;
  background:radial-gradient(80% 80% at 50% 40%,rgba(16,24,48,.9),rgba(3,4,9,.97));
  backdrop-filter:blur(6px);
  transition:opacity .8s ease,visibility .8s ease;
}
body.is-started #mv-cover{opacity:0;visibility:hidden}
#mv-cover h2{
  margin:0;font-family:"Noto Serif SC","Source Han Serif SC","Songti SC","STSong",serif;
  font-size:clamp(34px,6vw,88px);font-weight:600;letter-spacing:.06em;
}
#mv-cover p{margin:0;color:var(--muted);max-width:62ch;font-size:13px;letter-spacing:.12em}
#mv-start{
  appearance:none;margin-top:12px;border:1px solid rgba(158,210,255,.5);
  background:linear-gradient(135deg,rgba(158,210,255,.16),rgba(201,168,255,.16));
  color:var(--ink);font:inherit;letter-spacing:.22em;padding:14px 34px;border-radius:999px;
  cursor:pointer;transition:transform .3s ease,box-shadow .3s ease;
}
#mv-start:hover{transform:translateY(-2px);box-shadow:0 12px 40px rgba(120,160,255,.28)}
#mv-start:focus-visible{outline:2px solid var(--accent);outline-offset:4px}
@media (max-width: 860px){
  #mv-head{padding:5vh 6vw;max-width:100%}
  #mv-lyrics{left:4vw;right:4vw;width:auto;bottom:24vh;max-height:42vh;padding:14px 14px 22px}
  .mv-line{font-size:17px}
  #mv-foot{padding:14px 5vw 22px}
  .mv-row{flex-direction:column;align-items:stretch;gap:6px}
  .mv-clock{text-align:right}
  #mv-timing{left:4vw;right:4vw;width:auto;top:10vh}
}
@media (prefers-reduced-motion: reduce){
  .mv-shot,.mv-shot.is-active,.mv-shot.is-active img{transition:none;animation:none}
  .mv-line{transition:none}
}
</style>
</head>
<body data-seconds="{{.Seconds}}">
<div id="mv-shots">{{range .Shots}}<figure class="mv-shot" data-line="{{.Line}}"><img src="{{.Image}}" alt="{{.Alt}}"></figure>{{end}}</div>
<div id="mv-vignette"></div>
<header id="mv-head">
  <span class="mv-kicker">LUNAR MUSIC VIDEO</span>
  <h1>{{.Title}}</h1>
  <p>{{.Meta}}</p>
  <p class="mv-timeline{{if not .TimelineCalibrated}} is-estimated{{end}}">{{if .TimelineCalibrated}}时间轴 · ASR 校准{{else}}时间轴 · 权重估算（未校准）{{end}}</p>
</header>
<main id="mv-lyrics" aria-label="歌词">{{range .Lines}}<button type="button" class="mv-line{{if .ShowSection}} is-section{{end}}" data-start="{{.Start}}" data-end="{{.End}}">{{if .ShowSection}}<span class="mv-tag">{{.Section}}</span>{{end}}<span class="mv-text">{{.Text}}</span></button>{{end}}</main>

<button id="mv-tune" type="button" aria-controls="mv-timing" aria-expanded="false">⚙ 逐句对时</button>
<div id="mv-timing" role="dialog" aria-label="歌词逐句对时">
  <div class="tune-head">逐句对时<small>调整每句歌词出现与消失的秒数；应用后立即生效，并保存在本机浏览器。</small></div>
  <div id="mv-timing-rows">{{range $i, $l := .Lines}}<div class="tune-row" data-index="{{$i}}"><span class="idx">{{$i}}</span><span class="txt" title="{{.Text}}">{{.Text}}</span><input class="t-start" type="number" min="0" step="0.1" value="{{.Start}}" aria-label="第 {{$i}} 句开始秒"><input class="t-end" type="number" min="0" step="0.1" value="{{.End}}" aria-label="第 {{$i}} 句结束秒"></div>{{end}}</div>
  <div class="tune-actions">
    <button id="mv-timing-apply" type="button">应用</button>
    <button id="mv-timing-reset" type="button">恢复默认</button>
    <button id="mv-timing-close" type="button">收起</button>
  </div>
</div>

<footer id="mv-foot">
  <div class="mv-progress"><i id="mv-bar"></i></div>
  <div class="mv-row">
    <audio id="mv-audio" src="{{.Audio}}" controls preload="metadata"></audio>
    <span id="mv-clock" class="mv-clock">0:00 / {{.DurationText}}</span>
  </div>
  <p class="mv-note">分镜按歌词行序与歌词时间轴对齐 · {{.ShotCount}} 幅画面 / {{.LineCount}} 行歌词 · 可用「逐句对时」手动校准</p>
</footer>
<div id="mv-cover">
  <span class="mv-kicker">LUNAR MUSIC VIDEO</span>
  <h2>{{.Title}}</h2>
  <p>{{.Meta}}</p>
  <button id="mv-start" type="button">播放 MV</button>
</div>
<script>
(function () {
  var audio = document.getElementById('mv-audio');
  var lines = Array.prototype.slice.call(document.querySelectorAll('.mv-line'));
  var shots = Array.prototype.slice.call(document.querySelectorAll('.mv-shot'));
  var panel = document.getElementById('mv-lyrics');
  var bar = document.getElementById('mv-bar');
  var clock = document.getElementById('mv-clock');
  var startBtn = document.getElementById('mv-start');
  var fallback = parseFloat(document.body.getAttribute('data-seconds')) || 0;
  var lastActive = -1;
  var storeKey = 'lunar-mv-timing:{{.Title}}';
  var tuneBtn = document.getElementById('mv-tune');
  var tunePanel = document.getElementById('mv-timing');
  var tuneRows = Array.prototype.slice.call(document.querySelectorAll('#mv-timing-rows .tune-row'));
  var originals = lines.map(function (line) {
    return { start: line.getAttribute('data-start'), end: line.getAttribute('data-end') };
  });

  shots.forEach(function (shot, i) { shot.classList.add('v' + (i % 3)); });

  function total() {
    if (isFinite(audio.duration) && audio.duration > 0) { return audio.duration; }
    return fallback;
  }

  function fmt(seconds) {
    if (!isFinite(seconds) || seconds < 0) { seconds = 0; }
    var whole = Math.floor(seconds);
    var m = Math.floor(whole / 60);
    var s = whole % 60;
    return m + ':' + (s < 10 ? '0' + s : s);
  }

  function num(el, name) {
    var value = parseFloat(el.getAttribute(name));
    return isFinite(value) ? value : 0;
  }

  function shotFor(lineIndex) {
    var active = 0;
    for (var i = 0; i < shots.length; i++) {
      var startLine = parseInt(shots[i].getAttribute('data-line'), 10);
      if (startLine <= lineIndex + 1) { active = i; } else { break; }
    }
    return active;
  }

  function applyTime(t) {
    var active = -1;
    for (var i = 0; i < lines.length; i++) {
      var lineStart = num(lines[i], 'data-start');
      var lineEnd = num(lines[i], 'data-end');
      if (t >= lineStart - 0.12 && t < lineEnd) { active = i; break; }
    }
    if (active < 0 && lines.length > 0) {
      var lastEnd = num(lines[lines.length - 1], 'data-end');
      if (t >= lastEnd) { active = lines.length - 1; }
    }
    if (active !== lastActive) {
      for (var j = 0; j < lines.length; j++) {
        lines[j].classList.toggle('is-active', j === active);
      }
      if (active >= 0 && panel) {
        var target = lines[active];
        var top = target.offsetTop - panel.clientHeight * 0.45 + target.clientHeight / 2;
        if (typeof panel.scrollTo === 'function') {
          panel.scrollTo({ top: Math.max(0, top), behavior: 'smooth' });
        } else {
          panel.scrollTop = Math.max(0, top);
        }
      }
      lastActive = active;
    }
    var index = active >= 0 ? shotFor(active) : 0;
    for (var k = 0; k < shots.length; k++) {
      shots[k].classList.toggle('is-active', k === index);
    }
    if (bar) {
      bar.style.width = (total() > 0 ? Math.min(100, t / total() * 100) : 0) + '%';
    }
    if (clock) {
      clock.textContent = fmt(t) + ' / ' + fmt(total());
    }
  }

  function readTiming() {
    return tuneRows.map(function (row) {
      var startInput = row.querySelector('.t-start');
      var endInput = row.querySelector('.t-end');
      return { start: parseFloat(startInput.value), end: parseFloat(endInput.value) };
    });
  }

  function writeTiming(rows) {
    var duration = total();
    var prevStart = 0;
    rows.forEach(function (row, i) {
      if (!lines[i]) { return; }
      var start = isFinite(row.start) ? row.start : 0;
      var end = isFinite(row.end) ? row.end : start + 1;
      if (start < prevStart) { start = prevStart; }
      if (start < 0) { start = 0; }
      if (duration > 0 && start > duration) { start = duration; }
      if (end < start + 0.3) { end = start + 0.3; }
      if (duration > 0 && end > duration) { end = duration; }
      prevStart = start;
      lines[i].setAttribute('data-start', start.toFixed(2));
      lines[i].setAttribute('data-end', end.toFixed(2));
      var rowEl = tuneRows[i];
      if (rowEl) {
        rowEl.querySelector('.t-start').value = start.toFixed(1);
        rowEl.querySelector('.t-end').value = end.toFixed(1);
      }
    });
  }

  function persist(rows) {
    try { localStorage.setItem(storeKey, JSON.stringify(rows)); } catch (e) {}
  }

  function loadSaved() {
    try {
      var raw = localStorage.getItem(storeKey);
      if (!raw) { return false; }
      var rows = JSON.parse(raw);
      if (!rows || rows.length !== tuneRows.length) { return false; }
      rows.forEach(function (row, i) {
        var rowEl = tuneRows[i];
        if (!rowEl) { return; }
        rowEl.querySelector('.t-start').value = Number(row.start).toFixed(1);
        rowEl.querySelector('.t-end').value = Number(row.end).toFixed(1);
      });
      writeTiming(rows);
      return true;
    } catch (e) { return false; }
  }

  function setPanel(open) {
    if (!tunePanel || !tuneBtn) { return; }
    tunePanel.classList.toggle('is-open', open);
    tuneBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
  }

  if (tuneBtn) {
    tuneBtn.addEventListener('click', function () {
      setPanel(!tunePanel.classList.contains('is-open'));
    });
  }
  var tuneClose = document.getElementById('mv-timing-close');
  if (tuneClose) { tuneClose.addEventListener('click', function () { setPanel(false); }); }
  var tuneApply = document.getElementById('mv-timing-apply');
  if (tuneApply) {
    tuneApply.addEventListener('click', function () {
      var rows = readTiming();
      writeTiming(rows);
      persist(readTiming());
      applyTime(audio.currentTime || 0);
    });
  }
  var tuneReset = document.getElementById('mv-timing-reset');
  if (tuneReset) {
    tuneReset.addEventListener('click', function () {
      try { localStorage.removeItem(storeKey); } catch (e) {}
      originals.forEach(function (value, i) {
        var rowEl = tuneRows[i];
        if (!rowEl) { return; }
        rowEl.querySelector('.t-start').value = parseFloat(value.start).toFixed(1);
        rowEl.querySelector('.t-end').value = parseFloat(value.end).toFixed(1);
      });
      writeTiming(originals.map(function (v) { return { start: parseFloat(v.start), end: parseFloat(v.end) }; }));
      applyTime(audio.currentTime || 0);
    });
  }

  if (startBtn) {
    startBtn.addEventListener('click', function () {
      var promise = audio.play();
      if (promise && promise.catch) { promise.catch(function () {}); }
    });
  }

  audio.addEventListener('play', function () { document.body.classList.add('is-started'); });
  audio.addEventListener('timeupdate', function () { applyTime(audio.currentTime); });
  audio.addEventListener('loadedmetadata', function () { applyTime(audio.currentTime || 0); });
  audio.addEventListener('ended', function () { applyTime(audio.duration || 0); });

  lines.forEach(function (line) {
    line.addEventListener('click', function () {
      var target = num(line, 'data-start') + 0.02;
      audio.currentTime = target;
      if (audio.paused) {
        var promise = audio.play();
        if (promise && promise.catch) { promise.catch(function () {}); }
      }
      applyTime(target);
    });
  });

  loadSaved();
  applyTime(0);
})();
</script>
</body>
</html>
`
