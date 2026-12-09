// Traffic inspector: shows server-sent events from the stream URL. Lines are
// inserted as text, never as HTML.
(function () {
	"use strict";
	var root = document.getElementById("traffic");
	if (!root || !window.EventSource) {
		return;
	}
	var body = document.getElementById("traffic-lines");
	var status = document.getElementById("traffic-status");
	var pauseBtn = document.getElementById("traffic-pause");
	var maxRows = 2000;
	var paused = false;
	var held = 0;

	function where(l) {
		var peer = l.side === "upstream" ? "server" : "client " + l.conn;
		var arrow = l.dir === "in" ? peer + " → nubbe" : "nubbe → " + peer;
		return (l.network_id ? "net " + l.network_id + ": " : "") + arrow;
	}

	function cell(tr, text) {
		var td = document.createElement("td");
		td.textContent = text;
		tr.appendChild(td);
	}

	function add(l) {
		if (l.dropped) {
			var gap = document.createElement("tr");
			cell(gap, "");
			cell(gap, "");
			cell(gap, "… " + l.dropped + " line(s) dropped");
			body.appendChild(gap);
		}
		var tr = document.createElement("tr");
		cell(tr, (l.time || "").replace("T", " ").replace(/\.\d+Z$/, "").replace("Z", ""));
		cell(tr, where(l));
		cell(tr, l.line);
		body.appendChild(tr);
		while (body.rows.length > maxRows) {
			body.deleteRow(0);
		}
	}

	var es = new EventSource(root.getAttribute("data-stream"));
	es.addEventListener("open", function () {
		status.textContent = "Live";
	});
	es.addEventListener("error", function () {
		status.textContent = "Disconnected; reload to reconnect";
	});
	es.addEventListener("end", function () {
		status.textContent = "Stopped after an hour; reload to continue";
		es.close();
	});
	es.addEventListener("line", function (ev) {
		if (paused) {
			held++;
			status.textContent = "Paused (" + held + " line(s) skipped)";
			return;
		}
		add(JSON.parse(ev.data));
	});
	pauseBtn.addEventListener("click", function () {
		paused = !paused;
		held = 0;
		pauseBtn.textContent = paused ? "Resume" : "Pause";
		status.textContent = paused ? "Paused" : "Live";
	});
	document.getElementById("traffic-clear").addEventListener("click", function () {
		while (body.rows.length) {
			body.deleteRow(0);
		}
	});
})();
