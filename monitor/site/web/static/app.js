/* Draws the 7-day chart with the vendored uPlot from the JSON inlined in the
 * page (<script id="chart-data" type="application/json">), built by
 * site.Chart: points [ms, °C], days [startMs, endMs, long, short] in the
 * site's time zone, x window, y range (0–30 °C unless values fall outside),
 * tz and lang. No auto-refresh: the page is rendered once per visit. */
(function () {
    'use strict';

    var dataEl = document.getElementById('chart-data');
    var box = document.getElementById('chart');
    if (!dataEl || !box || typeof uPlot === 'undefined') {
        return; // the chart is optional; the current value is server-rendered
    }
    var d;
    try {
        d = JSON.parse(dataEl.textContent);
    } catch (e) {
        return;
    }
    if (!d.points || !d.points.length) {
        return;
    }

    var C = {                       // "Nachtblau"
        line: '#1e40af',
        band: 'rgba(30, 64, 175, 0.055)',
        grid: '#e3e7ef',
        axis: '#687189',
        bg: '#ffffff'
    };
    var FONT = '12px system-ui, -apple-system, "Segoe UI", Roboto, Helvetica, Arial, sans-serif';
    var GAP_MS = 60 * 60 * 1000;    // break the line where readings are missing > 1 h

    // series with a null between points further apart than GAP_MS
    var xs = [], ys = [];
    d.points.forEach(function (p, i) {
        if (i && p[0] - d.points[i - 1][0] > GAP_MS) {
            xs.push((p[0] + d.points[i - 1][0]) / 2);
            ys.push(null);
        }
        xs.push(p[0]);
        ys.push(p[1]);
    });
    var last = d.points[d.points.length - 1];

    var clock = new Intl.DateTimeFormat(d.lang === 'de' ? 'de-AT' : 'en-GB',
        { timeZone: d.tz, hour: '2-digit', minute: '2-digit', hour12: false });
    function dayOf(ms) {
        for (var i = 0; i < d.days.length; i++) {
            if (ms >= d.days[i][0] && ms < d.days[i][1]) return d.days[i];
        }
        return null;
    }
    function temp(v) {
        var s = v.toFixed(1);
        return (d.lang === 'de' ? s.replace('.', ',') : s) + '\u202f°C';
    }

    var tip = document.createElement('div');
    tip.className = 'tip';
    box.appendChild(tip);

    function width() { return box.clientWidth; }
    // close to square (4:3; almost 1:1 on phones), but never taller than what is left of the
    // window below the header, so the whole chart is visible without scrolling
    function height(w) {
        var top = box.getBoundingClientRect().top + window.scrollY;
        var avail = window.innerHeight - top - 50;   // card + page padding below
        return Math.round(Math.max(220, Math.min(w * (w < 500 ? 0.9 : 0.75), avail)));
    }
    // thin enough to show small ups and downs; thinner still on phones
    function lineWidth(w) { return w < 500 ? 1.1 : 1.5; }

    var ySplits = [];
    for (var v = d.yMin; v <= d.yMax; v += 5) ySplits.push(v);

    function makeOpts(w) { return {
        width: w,
        height: height(w),
        legend: { show: false },
        cursor: { x: false, y: false, points: { size: 8, fill: C.line, stroke: C.bg, width: 2 } },
        padding: [10, 8, 0, 0],
        scales: {
            x: { time: true, auto: false, range: [d.xMin, d.xMax] },
            y: { auto: false, range: [d.yMin, d.yMax] }
        },
        series: [{}, { stroke: C.line, width: lineWidth(w), points: { show: false }, spanGaps: false }],
        axes: [
            { // weekday names centred under each day; short names when narrow
                stroke: C.axis, font: FONT, size: 28, gap: 6,
                grid: { show: false }, ticks: { show: false },
                splits: function () {
                    return d.days.map(function (x) { return (x[0] + x[1]) / 2; })
                        .filter(function (m) { return m > d.xMin + 3 * 3600e3 && m < d.xMax - 3 * 3600e3; });
                },
                values: function (u, splits) {
                    var narrow = u.bbox.width / devicePixelRatio / 7 < 70;
                    return splits.map(function (m) {
                        var day = dayOf(m);
                        return day ? (narrow ? day[3] : day[2]) : '';
                    });
                }
            },
            { // °C every 5 degrees, labels outside the plot
                stroke: C.axis, font: FONT, size: 44, gap: 6,
                grid: { stroke: C.grid, width: 1 }, ticks: { show: false },
                splits: function () { return ySplits; },
                values: function (u, splits) { return splits.map(function (s) { return s + '°'; }); }
            }
        ],
        hooks: {
            drawAxes: [function (u) { // every other day shaded
                var c = u.ctx, left = u.bbox.left, right = u.bbox.left + u.bbox.width;
                c.save();
                c.fillStyle = C.band;
                d.days.forEach(function (day, i) {
                    if (i % 2) return;
                    var a = Math.max(u.valToPos(Math.max(day[0], d.xMin), 'x', true), left);
                    var b = Math.min(u.valToPos(Math.min(day[1], d.xMax), 'x', true), right);
                    if (b > a) c.fillRect(a, u.bbox.top, b - a, u.bbox.height);
                });
                c.restore();
            }],
            draw: [function (u) { // the newest value as a dot at the line's end
                var c = u.ctx, r = devicePixelRatio;
                c.save();
                c.fillStyle = C.line;
                c.strokeStyle = C.bg;
                c.lineWidth = 2 * r;
                c.beginPath();
                c.arc(u.valToPos(last[0], 'x', true), u.valToPos(last[1], 'y', true), 3.5 * r, 0, 2 * Math.PI);
                c.fill();
                c.stroke();
                c.restore();
            }],
            setCursor: [function (u) { // tooltip: weekday, time, value
                var i = u.cursor.idx;
                if (i == null || u.data[1][i] == null) {
                    tip.style.display = 'none';
                    return;
                }
                var x = u.data[0][i], y = u.data[1][i], day = dayOf(x);
                tip.textContent = (day ? day[3] + ' ' : '') + clock.format(new Date(x)) + ' · ' + temp(y);
                var ob = u.over.getBoundingClientRect(), bb = box.getBoundingClientRect();
                tip.style.left = (ob.left - bb.left + u.valToPos(x, 'x')) + 'px';
                tip.style.top = (ob.top - bb.top + u.valToPos(y, 'y')) + 'px';
                tip.style.display = 'block';
            }]
        }
    }; }

    var plot = new uPlot(makeOpts(width()), [xs, ys], box);
    var lastW = width(), lastH = height(lastW);
    window.addEventListener('resize', function () {
        var w = width(), h = height(w);
        if (w === lastW && h === lastH) return;
        if (lineWidth(w) !== lineWidth(lastW)) {
            // the line width is fixed per plot: rebuild when crossing the breakpoint
            plot.destroy();
            plot = new uPlot(makeOpts(w), [xs, ys], box);
        } else {
            plot.setSize({ width: w, height: h });
        }
        lastW = w;
        lastH = h;
    });
})();
