package Musician

// mv_template.go 音乐 MV 页面模板：深空月色、歌词随唱高亮、分镜按时间轴切换。
//
// 页面脚本只做三件事：
//  1. 把音频播放位置映射到歌词行，用于高亮当前正在唱的那一句；
//  2. 把播放位置映射到分镜的显示区间（data-start / data-end）：分镜的区间由
//     后端按「本幅起点 → 下一幅起点」绑定，空档时上一幅持续显示，绝不闪回；
//  3. 在分镜之间做多种淡入 / 推拉 / 擦除 / 光晕转场，避免硬切。
//
// 时间轴由后端强制对齐或字词权重估算给出；页面不再提供手动逐句对时面板，
// 只展示最终生效的时间轴。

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

/* ==== 画面层 ==== */
#mv-shots{position:fixed;inset:0;z-index:0;background:radial-gradient(120% 90% at 50% 20%,#101a33 0%,#070912 58%,#030409 100%)}
.mv-shot{
  position:absolute;inset:0;margin:0;opacity:0;
  transform:scale(1.06);
  filter:blur(8px) saturate(.92) brightness(.9);
  transition:opacity 1s ease, transform 1.6s cubic-bezier(.22,.61,.36,1), filter 1.2s ease;
  will-change:opacity,transform,filter,clip-path;
}
.mv-shot img{width:100%;height:100%;object-fit:cover;display:block;filter:saturate(.96) contrast(1.05)}
.mv-shot.is-active{opacity:1;transform:scale(1);filter:blur(0) saturate(1.03) brightness(1)}
.mv-shot.is-active img{animation:mvDriftA 26s ease-in-out both}
.mv-shot.v1.is-active img{animation-name:mvDriftB}
.mv-shot.v2.is-active img{animation-name:mvDriftC}
.mv-shot.v3.is-active img{animation-name:mvDriftB}
.mv-shot.v4.is-active img{animation-name:mvDriftC}
.mv-shot.v5.is-active img{animation-name:mvDriftA}

/* 六种入场转场：淡入上浮 / 左擦除 / 右擦除 / 景深推近 / 上提擦除 / 光圈展开 */
.mv-shot.v0.is-active{animation:mvFadeUp 1.1s cubic-bezier(.22,.61,.36,1) both}
.mv-shot.v1.is-active{animation:mvWipeLeft 1.05s cubic-bezier(.65,.02,.28,1) both}
.mv-shot.v2.is-active{animation:mvWipeRight 1.05s cubic-bezier(.65,.02,.28,1) both}
.mv-shot.v3.is-active{animation:mvDepth 1.2s cubic-bezier(.22,.61,.36,1) both}
.mv-shot.v4.is-active{animation:mvWipeUp 1.05s cubic-bezier(.65,.02,.28,1) both}
.mv-shot.v5.is-active{animation:mvIris 1.15s cubic-bezier(.22,.61,.36,1) both}

@keyframes mvFadeUp{
  from{opacity:0;transform:scale(1.08) translateY(2.4%);filter:blur(10px) brightness(.86)}
  to{opacity:1;transform:scale(1) translateY(0);filter:blur(0) brightness(1)}
}
@keyframes mvWipeLeft{
  from{opacity:.35;clip-path:inset(0 0 0 100%);transform:scale(1.12) translateX(2%)}
  to{opacity:1;clip-path:inset(0 0 0 0);transform:scale(1) translateX(0)}
}
@keyframes mvWipeRight{
  from{opacity:.35;clip-path:inset(0 100% 0 0);transform:scale(1.12) translateX(-2%)}
  to{opacity:1;clip-path:inset(0 0 0 0);transform:scale(1) translateX(0)}
}
@keyframes mvDepth{
  from{opacity:0;transform:scale(1.24);filter:blur(16px) brightness(.78)}
  to{opacity:1;transform:scale(1);filter:blur(0) brightness(1)}
}
@keyframes mvWipeUp{
  from{opacity:.4;clip-path:inset(100% 0 0 0);transform:scale(1.1) translateY(2.5%)}
  to{opacity:1;clip-path:inset(0 0 0 0);transform:scale(1) translateY(0)}
}
@keyframes mvIris{
  from{opacity:.2;clip-path:circle(0% at 50% 46%);transform:scale(1.18)}
  to{opacity:1;clip-path:circle(78% at 50% 46%);transform:scale(1)}
}

@keyframes mvDriftA{from{transform:scale(1.01) translateX(-1.2%)}to{transform:scale(1.075) translateX(1.2%)}}
@keyframes mvDriftB{from{transform:scale(1.06) translateY(1%)}to{transform:scale(1.01) translateY(-1.2%)}}
@keyframes mvDriftC{from{transform:scale(1.02) rotate(.4deg)}to{transform:scale(1.08) rotate(-.4deg)}}

/* ==== 压暗与质感层：保证文字清晰，又不把画面压成灰板 ==== */
#mv-vignette{
  position:fixed;inset:0;z-index:1;pointer-events:none;
  background:
    linear-gradient(180deg,rgba(3,4,9,.78) 0%,rgba(3,4,9,0) 24%,rgba(3,4,9,0) 40%,rgba(3,4,9,.55) 66%,rgba(3,4,9,.94) 100%),
    radial-gradient(96% 78% at 50% 48%,rgba(0,0,0,0) 34%,rgba(0,0,0,.62) 100%);
}
body::after{
  content:"";position:fixed;inset:0;z-index:2;pointer-events:none;opacity:.045;
  background-image:radial-gradient(rgba(255,255,255,.9) .5px,transparent .6px);
  background-size:3px 3px;
}

/* ==== 标题 ==== */
#mv-head{position:fixed;left:0;top:0;z-index:4;padding:5vh 5vw;max-width:min(720px,58vw);pointer-events:none}
.mv-kicker{display:block;font-size:11px;letter-spacing:.42em;color:var(--accent);margin-bottom:10px}
#mv-head h1{
  margin:0;font-family:"Noto Serif SC","Source Han Serif SC","Songti SC","STSong",serif;
  font-size:clamp(28px,3.8vw,58px);font-weight:600;letter-spacing:.05em;
  text-shadow:0 4px 40px rgba(0,0,0,.78),0 1px 3px #000;
}
#mv-head p{margin:10px 0 0;color:var(--muted);font-size:13px;letter-spacing:.12em;text-shadow:0 2px 12px #000}
#mv-head p.mv-timeline{display:inline-flex;align-items:center;gap:7px;margin-top:12px;font-size:11px;letter-spacing:.18em;color:var(--dim)}
#mv-head p.mv-timeline::before{content:"";width:6px;height:6px;border-radius:50%;background:var(--accent);box-shadow:0 0 9px var(--accent)}
#mv-head p.mv-timeline.is-estimated{color:rgba(255,196,120,.78)}
#mv-head p.mv-timeline.is-estimated::before{background:rgba(255,196,120,.92);box-shadow:0 0 9px rgba(255,196,120,.7)}

/* ==== 歌词：画面底部居中的渐变带，不再用独立卡片遮挡画面 ==== */
#mv-lyrics{
  position:fixed;left:50%;bottom:15vh;z-index:6;
  width:min(900px,88vw);max-height:34vh;
  transform:translateX(-50%);
  display:flex;flex-direction:column;align-items:center;gap:2px;
  overflow:auto;padding:26px 8px 30px;
  scrollbar-width:none;
  -webkit-mask-image:linear-gradient(180deg,transparent 0%,#000 16%,#000 84%,transparent 100%);
  mask-image:linear-gradient(180deg,transparent 0%,#000 16%,#000 84%,transparent 100%);
}
#mv-lyrics::-webkit-scrollbar{display:none}
.mv-line{
  appearance:none;border:0;background:none;text-align:center;color:rgba(246,242,255,.5);
  font:inherit;font-size:clamp(17px,1.45vw,25px);line-height:1.5;font-weight:500;
  padding:6px 14px;border-radius:12px;cursor:pointer;
  transform:scale(.97);transform-origin:center bottom;
  text-shadow:0 2px 20px rgba(0,0,0,.96),0 0 8px rgba(0,0,0,.88);
  transition:color .42s ease,transform .42s ease,text-shadow .42s ease,opacity .42s ease;
}
.mv-line:hover{color:var(--muted)}
.mv-line:focus-visible{outline:1px solid var(--accent);outline-offset:4px}
.mv-line.is-active{
  color:#fff;transform:scale(1.05);
  text-shadow:0 0 26px rgba(158,210,255,.55),0 3px 20px #000,0 0 6px rgba(0,0,0,.95);
}
.mv-tag{display:block;font-size:10px;letter-spacing:.3em;color:var(--accent2);margin-bottom:3px;text-shadow:0 2px 8px #000}

/* ==== 底栏 ==== */
#mv-foot{
  position:fixed;left:0;right:0;bottom:0;z-index:7;padding:16px 5vw 22px;
  background:linear-gradient(180deg,rgba(3,4,9,0),rgba(3,4,9,.62) 42%,rgba(3,4,9,.94));
}
.mv-progress{height:2px;background:var(--line);border-radius:999px;overflow:hidden;margin-bottom:10px}
.mv-progress i{display:block;height:100%;width:0;background:linear-gradient(90deg,var(--accent),var(--accent2));transition:width .2s linear}
.mv-row{display:flex;align-items:center;gap:16px}
#mv-audio{flex:1;min-width:0;width:100%;height:34px;accent-color:var(--accent);opacity:.94}
.mv-clock{font-variant-numeric:tabular-nums;font-size:12px;color:var(--muted);white-space:nowrap}
.mv-note{margin:8px 0 0;font-size:11px;letter-spacing:.08em;color:var(--dim)}

/* ==== 封面 ==== */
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
  #mv-lyrics{width:90vw;bottom:19vh;max-height:32vh;padding:22px 4px 26px}
  .mv-line{font-size:17px}
  #mv-foot{padding:14px 5vw 20px}
  .mv-row{flex-direction:column;align-items:stretch;gap:6px}
  .mv-clock{text-align:right}
}
@media (prefers-reduced-motion: reduce){
  .mv-shot,.mv-shot.is-active,.mv-shot.is-active img{transition:none;animation:none}
  .mv-line{transition:none}
}
</style>
</head>
<body data-seconds="{{.Seconds}}">
<div id="mv-shots">{{range .Shots}}<figure class="mv-shot" data-line="{{.Line}}" data-start="{{.Start}}" data-end="{{.End}}"><img src="{{.Image}}" alt="{{.Alt}}"></figure>{{end}}</div>
<div id="mv-vignette"></div>
<header id="mv-head">
  <span class="mv-kicker">LUNAR MUSIC VIDEO</span>
  <h1>{{.Title}}</h1>
  <p>{{.Meta}}</p>
  <p class="mv-timeline{{if not .TimelineCalibrated}} is-estimated{{end}}">{{if .TimelineCalibrated}}时间轴 · 演唱对齐{{else}}时间轴 · 字词估算{{end}}</p>
</header>
<main id="mv-lyrics" aria-label="歌词">{{range .Lines}}<button type="button" class="mv-line{{if .ShowSection}} is-section{{end}}" data-start="{{.Start}}" data-end="{{.End}}">{{if .ShowSection}}<span class="mv-tag">{{.Section}}</span>{{end}}<span class="mv-text">{{.Text}}</span></button>{{end}}</main>

<footer id="mv-foot">
  <div class="mv-progress"><i id="mv-bar"></i></div>
  <div class="mv-row">
    <audio id="mv-audio" src="{{.Audio}}" controls preload="metadata"></audio>
    <span id="mv-clock" class="mv-clock">0:00 / {{.DurationText}}</span>
  </div>
  <p class="mv-note">分镜与歌词时间轴逐段绑定 · {{.ShotCount}} 幅画面 / {{.LineCount}} 行歌词</p>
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
  var lastLine = -1;
  var lastShot = -1;

  shots.forEach(function (shot, i) { shot.classList.add('v' + (i % 6)); });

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

  // 当前应展示的分镜：取起点不晚于播放位置的最后一幅。
  // 相邻分镜之间存在空档时，这条规则让上一幅一直延续到下一幅真正开始，
  // 不会出现空档闪回第一幅，也不会把 A 分镜的画面带进 B 分镜的区间。
  function shotForTime(t) {
    var active = 0;
    for (var i = 0; i < shots.length; i++) {
      var start = num(shots[i], 'data-start');
      if (t + 0.02 >= start) { active = i; } else { break; }
    }
    return active;
  }

  // 当前正在唱的歌词行：取起点不晚于播放位置的最后一句；
  // 句与句之间的器乐空档继续保持上一句的高亮，不做闪烁式清空。
  function lineForTime(t) {
    var active = -1;
    for (var i = 0; i < lines.length; i++) {
      if (t + 0.12 >= num(lines[i], 'data-start')) { active = i; } else { break; }
    }
    return active;
  }

  function applyTime(t) {
    var line = lineForTime(t);
    if (line !== lastLine) {
      for (var j = 0; j < lines.length; j++) {
        lines[j].classList.toggle('is-active', j === line);
      }
      if (line >= 0 && panel) {
        var target = lines[line];
        var top = target.offsetTop - panel.clientHeight * 0.45 + target.clientHeight / 2;
        if (typeof panel.scrollTo === 'function') {
          panel.scrollTo({ top: Math.max(0, top), behavior: 'smooth' });
        } else {
          panel.scrollTop = Math.max(0, top);
        }
      }
      lastLine = line;
    }

    var index = shots.length > 0 ? shotForTime(t) : -1;
    if (index !== lastShot) {
      for (var k = 0; k < shots.length; k++) {
        shots[k].classList.toggle('is-active', k === index);
      }
      lastShot = index;
    }

    if (bar) {
      bar.style.width = (total() > 0 ? Math.min(100, t / total() * 100) : 0) + '%';
    }
    if (clock) {
      clock.textContent = fmt(t) + ' / ' + fmt(total());
    }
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

  applyTime(0);
})();
</script>
</body>
</html>
`
