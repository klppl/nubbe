// Network form: presets, connection-dependent fields and an address preview.
// The form works without this script; the server applies the same rules.
(function () {
	"use strict";
	var form = document.getElementById("network-form");
	if (!form) {
		return;
	}
	var preset = form.querySelector("#preset");
	var host = form.querySelector("#host");
	var port = form.querySelector("#port");
	var name = form.querySelector("#name");
	var preview = form.querySelector("#addr-preview");
	var radios = form.querySelectorAll('input[name="conn"]');
	var defaults = { tls: "6697", plain: "6667" };

	function conn() {
		for (var i = 0; i < radios.length; i++) {
			if (radios[i].checked) {
				return radios[i].value;
			}
		}
		return "tls";
	}

	function update() {
		var c = conn();
		form.classList.toggle("conn-unix", c === "unix");
		port.placeholder = defaults[c] || "";
		var h = host.value.trim();
		var text = "";
		if (c === "unix") {
			text = h ? "irc+unix://" + h : "";
		} else if (h && h.indexOf("://") < 0) {
			text = (c === "plain" ? "irc+insecure://" : "ircs://") + h + ":" + (port.value.trim() || defaults[c]);
		}
		preview.textContent = text;
		preview.parentNode.hidden = !text;
		host.placeholder = c === "unix" ? "/run/ircd/ircd.sock" : "irc.libera.chat";
	}

	function setConn(value) {
		for (var i = 0; i < radios.length; i++) {
			radios[i].checked = radios[i].value === value;
		}
	}

	if (preset) {
		preset.addEventListener("change", function () {
			var o = preset.options[preset.selectedIndex];
			if (!o.value) {
				return;
			}
			host.value = o.dataset.host;
			port.value = o.dataset.port;
			setConn(o.dataset.conn);
			name.value = o.dataset.name;
			update();
		});
	}
	for (var i = 0; i < radios.length; i++) {
		radios[i].addEventListener("change", function () {
			// Switch the port along with the connection kind, unless the
			// user typed a custom one.
			var p = port.value.trim();
			if (p === defaults.tls || p === defaults.plain) {
				port.value = defaults[conn()] || "";
			}
			update();
		});
	}
	host.addEventListener("input", update);
	port.addEventListener("input", update);
	update();
})();
