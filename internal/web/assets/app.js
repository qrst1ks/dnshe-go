    (function () {
      "use strict";

      var $ = function (id) { return document.getElementById(id); };
      var state = {
        loaded: false,
        dirty: false,
        filter: "all",
        results: [],
        logs: [],
        source: "url",
        offline: false,
        polling: false,
        saving: false,
        interfacesLoaded: false,
        activeProvider: false
      };

      function esc(value) {
        return String(value == null ? "" : value)
          .replace(/&/g, "&amp;")
          .replace(/</g, "&lt;")
          .replace(/>/g, "&gt;")
          .replace(/"/g, "&quot;")
          .replace(/'/g, "&#39;");
      }

      function icon(name) {
        return '<svg class="icon" aria-hidden="true"><use href="#i-' + name + '"></use></svg>';
      }

      function cleanList(values) {
        var seen = {};
        var out = [];
        (values || []).forEach(function (value) {
          var item = String(value == null ? "" : value).trim();
          if (!item) return;
          var key = item.toLowerCase();
          if (seen[key]) return;
          seen[key] = true;
          out.push(item);
        });
        return out;
      }

      function humanDuration(raw) {
        var sec = Number(raw) || 0;
        if (sec <= 0) return "--";
        if (sec < 60) return sec + " 秒";
        if (sec < 3600) return Math.round(sec / 60) + " 分钟";
        var hours = Math.floor(sec / 3600);
        var minutes = Math.round((sec % 3600) / 60);
        return minutes === 0 ? hours + " 小时" : hours + " 小时 " + minutes + " 分";
      }

      function timeAgo(value) {
        if (!value) return "--";
        var time = new Date(value).getTime();
        if (!isFinite(time)) return "--";
        var diff = Math.max(0, (Date.now() - time) / 1000);
        if (diff < 10) return "刚刚";
        if (diff < 60) return Math.floor(diff) + " 秒前";
        if (diff < 3600) return Math.floor(diff / 60) + " 分钟前";
        if (diff < 86400) return Math.floor(diff / 3600) + " 小时前";
        if (diff < 604800) return Math.floor(diff / 86400) + " 天前";
        return new Date(time).toLocaleDateString();
      }

      function formatAbsolute(value) {
        if (!value) return "--";
        var time = new Date(value);
        return isNaN(time.getTime()) ? String(value) : time.toLocaleString();
      }

      function toast(type, message) {
        var box = $("toasts");
        var el = document.createElement("div");
        el.className = "toast " + type;
        var iconName = type === "success" ? "check" : type === "error" ? "alert" : "info";
        el.innerHTML = '<span class="toast-icon">' + icon(iconName) + '</span><span class="toast-msg"></span><button class="toast-close" type="button" aria-label="关闭通知">' + icon("x") + '</button>';
        el.querySelector(".toast-msg").textContent = message;
        function dismiss() {
          clearTimeout(timer);
          if (!el.parentNode) return;
          el.classList.add("leaving");
          setTimeout(function () { el.remove(); }, 180);
        }
        var timer = setTimeout(dismiss, 4200);
        el.querySelector(".toast-close").addEventListener("click", dismiss);
        box.appendChild(el);
      }

      function showAlert(problems) {
        var box = $("alert");
        var list = $("alert-list");
        if (!Array.isArray(problems) || problems.length === 0) {
          box.hidden = true;
          list.innerHTML = "";
          return;
        }
        list.innerHTML = problems.map(function (item) { return "<li>" + esc(item) + "</li>"; }).join("");
        box.hidden = false;
        box.scrollIntoView({ behavior: "smooth", block: "nearest" });
      }

      function hideAlert() {
        showAlert([]);
      }

      function chipValues(id) {
        return Array.prototype.map.call($(id).querySelectorAll(".chip"), function (chip) {
          return chip.getAttribute("data-value") || "";
        });
      }

      function makeChip(value) {
        var chip = document.createElement("span");
        chip.className = "chip";
        chip.setAttribute("data-value", value);
        chip.title = value;
        var label = document.createElement("span");
        label.className = "chip-text";
        label.textContent = value;
        var remove = document.createElement("button");
        remove.type = "button";
        remove.className = "chip-remove";
        remove.setAttribute("aria-label", "移除 " + value);
        remove.innerHTML = icon("x");
        chip.appendChild(label);
        chip.appendChild(remove);
        return chip;
      }

      function updateChipCount(id) {
        var box = $(id);
        var counterId = box.getAttribute("data-counter");
        if (!counterId) return;
        var unit = box.getAttribute("data-counter-unit") || "个";
        $(counterId).textContent = box.querySelectorAll(".chip").length + " " + unit;
      }

      function setChips(id, values) {
        var box = $(id);
        var entry = box.querySelector(".chip-entry");
        Array.prototype.forEach.call(box.querySelectorAll(".chip"), function (chip) { chip.remove(); });
        cleanList(values).forEach(function (value) {
          box.insertBefore(makeChip(value), entry);
        });
        updateChipCount(id);
      }

      function addChip(id, raw) {
        var value = String(raw == null ? "" : raw).trim().replace(/,$/, "").trim();
        if (!value) return false;
        var lower = value.toLowerCase();
        var exists = chipValues(id).some(function (item) { return item.toLowerCase() === lower; });
        if (exists) return false;
        var box = $(id);
        var entry = box.querySelector(".chip-entry");
        box.insertBefore(makeChip(value), entry);
        updateChipCount(id);
        markDirty();
        return true;
      }

      function setupChips(id) {
        var box = $(id);
        var entry = box.querySelector(".chip-entry");

        function commit() {
          var parts = entry.value.split(/[\s,]+/);
          var added = false;
          parts.forEach(function (part) { if (addChip(id, part)) added = true; });
          if (added) entry.value = "";
        }

        box.addEventListener("click", function (event) {
          var remove = event.target.closest(".chip-remove");
          if (remove) {
            var chip = remove.closest(".chip");
            if (chip) chip.remove();
            updateChipCount(id);
            markDirty();
            entry.focus();
            return;
          }
          if (event.target === box) entry.focus();
        });

        entry.addEventListener("keydown", function (event) {
          if (event.key === "Enter" || event.key === ",") {
            event.preventDefault();
            commit();
            return;
          }
          if (event.key === "Backspace" && entry.value === "") {
            var chips = box.querySelectorAll(".chip");
            if (chips.length === 0) return;
            chips[chips.length - 1].remove();
            updateChipCount(id);
            markDirty();
          }
        });

        entry.addEventListener("paste", function (event) {
          var clipboard = event.clipboardData || window.clipboardData;
          var text = clipboard ? clipboard.getData("text") : "";
          if (!text || !/[\s,]/.test(text)) return;
          event.preventDefault();
          text.split(/[\s,]+/).forEach(function (part) { addChip(id, part); });
        });

        entry.addEventListener("blur", commit);
      }

      function hasSecret(input) {
        return input.value.trim() !== "" || input.getAttribute("data-saved") === "true";
      }

      function providerInfo() {
        return {
          dnshe: {
            enabled: $("dnshe-enable").checked,
            configured: hasSecret($("dnshe-api-key")) && hasSecret($("dnshe-api-secret")),
            domains: chipValues("dnshe-domains").length
          },
          cloudflare: {
            enabled: $("cloudflare-enable").checked,
            configured: hasSecret($("cloudflare-api-token")),
            domains: chipValues("cloudflare-domains").length
          }
        };
      }

      function paintProviderCard(prefix, info) {
        var card = $(prefix + "-card");
        var pill = $(prefix + "-state");
        card.classList.toggle("is-off", !info.enabled);
        var label;
        var kind;
        if (!info.enabled) {
          label = "已停用";
          kind = "is-off";
        } else if (!info.configured) {
          label = "待填写凭据";
          kind = "is-warn";
        } else if (info.domains === 0) {
          label = "待添加域名";
          kind = "is-warn";
        } else {
          label = "已启用";
          kind = "is-on";
        }
        pill.className = "status-pill " + kind;
        pill.innerHTML = '<span class="dot"></span>' + label;
      }

      function highlightPresets() {
        Array.prototype.forEach.call(document.querySelectorAll(".preset"), function (button) {
          var target = button.getAttribute("data-target");
          var value = Number(button.getAttribute("data-value"));
          button.classList.toggle("active", Number($(target).value) === value);
        });
      }

      function updateProviderUI() {
        var info = providerInfo();
        paintProviderCard("dnshe", info.dnshe);
        paintProviderCard("cloudflare", info.cloudflare);

        var enabled = [];
        var domains = 0;
        if (info.dnshe.enabled) {
          enabled.push({ name: "DNSHE", icon: "globe" });
          domains += info.dnshe.domains;
        }
        if (info.cloudflare.enabled) {
          enabled.push({ name: "Cloudflare", icon: "cloud" });
          domains += info.cloudflare.domains;
        }

        $("provider-summary").innerHTML = enabled.length === 0
          ? '<span class="hero-provider is-empty">未启用服务商</span>'
          : enabled.map(function (item) {
              return '<span class="hero-provider">' + icon(item.icon) + esc(item.name) + '</span>';
            }).join("");

        $("provider-count").textContent = enabled.length ? enabled.length + " 个已启用" : "未启用";
        $("domain-count").textContent = String(domains);
        $("domain-summary").textContent = enabled.length
          ? enabled.map(function (item) { return item.name; }).join(" · ")
          : "未启用服务商";
        $("interval-display").textContent = humanDuration(Number($("interval").value));
        $("ttl-display").textContent = "TTL " + (Number($("ttl").value) || 0) + " 秒";
        highlightPresets();
      }

      var SOURCE_LABELS = { url: "URL 接口", interface: "本机网卡", cmd: "自定义命令" };

      function setSourceMode(source, silent) {
        if (source !== "url" && source !== "interface" && source !== "cmd") source = "url";
        state.source = source;
        $("ipv6-source").value = source;
        $("source-current-mode").textContent = SOURCE_LABELS[source];
        Array.prototype.forEach.call(document.querySelectorAll(".seg-btn[data-source]"), function (button) {
          var active = button.getAttribute("data-source") === source;
          button.classList.toggle("active", active);
          button.setAttribute("aria-selected", active ? "true" : "false");
        });
        Array.prototype.forEach.call(document.querySelectorAll("[data-panel]"), function (panel) {
          panel.hidden = panel.getAttribute("data-panel") !== source;
        });
        if (!silent) markDirty();
      }

      function selectInterface(name) {
        var select = $("ipv6-interface");
        var value = name || "";
        var exists = Array.prototype.some.call(select.options, function (option) { return option.value === value; });
        if (value && !exists) {
          var option = document.createElement("option");
          option.value = value;
          option.textContent = value + "（当前配置）";
          select.appendChild(option);
        }
        select.value = value;
      }

      async function loadInterfaces(selected, force) {
        if (state.interfacesLoaded && !force) {
          if (selected != null) selectInterface(selected);
          return;
        }
        var select = $("ipv6-interface");
        var current = selected != null ? selected : select.value;
        var button = $("refresh-interfaces");
        button.classList.add("spinning");
        try {
          var res = await fetch("/api/interfaces", { cache: "no-store" });
          var data = await res.json();
          var items = Array.isArray(data.interfaces) ? data.interfaces : [];
          select.innerHTML = "";
          var auto = document.createElement("option");
          auto.value = "";
          auto.textContent = "自动选择有公网 IPv6 的网卡";
          select.appendChild(auto);
          items.forEach(function (item) {
            var option = document.createElement("option");
            option.value = item.name || "";
            option.textContent = item.label || item.name || "";
            select.appendChild(option);
          });
          selectInterface(current || "");
          state.interfacesLoaded = true;
        } catch (err) {
          if (select.options.length === 0) {
            var fallback = document.createElement("option");
            fallback.value = current || "";
            fallback.textContent = current ? current + "（当前配置）" : "无法读取网卡，自动选择";
            select.appendChild(fallback);
            select.value = current || "";
          }
          if (force) toast("error", "读取网卡列表失败");
        } finally {
          button.classList.remove("spinning");
        }
      }

      function resetReveal(input) {
        input.type = "password";
        input.removeAttribute("data-revealed");
        var button = document.querySelector('[data-reveal-for="' + input.id + '"]');
        if (!button) return;
        button.innerHTML = icon("eye");
        button.setAttribute("aria-label", "显示完整密钥");
        button.title = "显示完整密钥";
        button.disabled = false;
      }

      function setSecretField(input, masked, placeholder) {
        resetReveal(input);
        input.value = "";
        input.setAttribute("data-saved", masked ? "true" : "false");
        input.placeholder = masked || placeholder;
        input.title = masked ? "已保存，留空保持不变" : "";
        var tag = document.querySelector('[data-secret-tag="' + input.id + '"]');
        if (!tag) return;
        tag.textContent = masked ? "已保存" : "未设置";
        tag.title = masked ? "已保存，留空保持不变" : "";
        tag.className = "mini-tag" + (masked ? " ok" : "");
      }

      function fillConfig(cfg) {
        cfg = cfg || {};
        $("interval").value = cfg.interval_seconds || 300;
        $("ttl").value = cfg.ttl || 600;

        var dnshe = cfg.dnshe || {};
        $("dnshe-enable").checked = dnshe.enable === true;
        setSecretField($("dnshe-api-key"), dnshe.api_key_masked, "请输入 DNSHE API Key");
        setSecretField($("dnshe-api-secret"), dnshe.api_secret_masked, "请输入 DNSHE API Secret");
        $("dnshe-api-base-url").value = dnshe.api_base_url || "";
        setChips("dnshe-domains", dnshe.domains || []);

        var cloudflare = cfg.cloudflare || {};
        $("cloudflare-enable").checked = cloudflare.enable === true;
        setSecretField($("cloudflare-api-token"), cloudflare.api_token_masked, "请输入 Cloudflare API Token");
        $("cloudflare-api-base-url").value = cloudflare.api_base_url || "";
        setChips("cloudflare-domains", cloudflare.domains || []);

        var dnsheReady = dnshe.enable === true && !!dnshe.api_key_masked && (dnshe.domains || []).length > 0;
        var cloudflareReady = cloudflare.enable === true && !!cloudflare.api_token_masked && (cloudflare.domains || []).length > 0;
        state.activeProvider = dnsheReady || cloudflareReady;

        var ipv6 = cfg.ipv6 || {};
        setSourceMode(ipv6.source || "url", true);
        loadInterfaces(ipv6.interface || "");
        $("ipv6-command").value = ipv6.command || "";
        setChips("ipv6-urls", ipv6.urls || []);
        $("ipv6-use-proxy").checked = !!ipv6.use_proxy;

        updateProviderUI();
        hideAlert();
        $("save").classList.remove("is-dirty");
      }

      function markDirty() {
        state.dirty = true;
        $("save").classList.add("is-dirty");
        updateProviderUI();
        hideAlert();
      }

      function readConfig() {
        return {
          interval_seconds: Number($("interval").value || 300),
          ttl: Number($("ttl").value || 600),
          dnshe: {
            enable: $("dnshe-enable").checked,
            api_key: $("dnshe-api-key").value.trim(),
            api_secret: $("dnshe-api-secret").value.trim(),
            api_base_url: $("dnshe-api-base-url").value.trim(),
            domains: chipValues("dnshe-domains")
          },
          cloudflare: {
            enable: $("cloudflare-enable").checked,
            api_token: $("cloudflare-api-token").value.trim(),
            api_base_url: $("cloudflare-api-base-url").value.trim(),
            domains: chipValues("cloudflare-domains")
          },
          ipv6: {
            source: $("ipv6-source").value,
            urls: chipValues("ipv6-urls"),
            interface: $("ipv6-interface").value,
            command: $("ipv6-command").value.trim(),
            use_proxy: $("ipv6-use-proxy").checked
          }
        };
      }

      function validateBeforeSave(cfg) {
        var problems = [];
        if (!cfg.dnshe.enable && !cfg.cloudflare.enable) problems.push("请至少启用一个 DNS 服务商");
        if (cfg.dnshe.enable) {
          if (!hasSecret($("dnshe-api-key"))) problems.push("请填写 DNSHE API Key");
          if (!hasSecret($("dnshe-api-secret"))) problems.push("请填写 DNSHE API Secret");
          if (cfg.dnshe.domains.length === 0) problems.push("请为 DNSHE 添加至少一个域名");
        }
        if (cfg.cloudflare.enable) {
          if (!hasSecret($("cloudflare-api-token"))) problems.push("请填写 Cloudflare API Token");
          if (cfg.cloudflare.domains.length === 0) problems.push("请为 Cloudflare 添加至少一个域名");
        }
        if (cfg.ipv6.source === "url" && cfg.ipv6.urls.length === 0) problems.push("URL 来源至少需要一个接口地址");
        if (cfg.ipv6.source === "cmd") {
          if (!cfg.ipv6.command) problems.push("命令来源需要填写执行命令");
          if (!$("ipv6-cmd-confirm").checked) problems.push("请先勾选「我确认在本机执行该命令」");
        }
        return problems;
      }

      function setConnection(ok) {
        if (ok) {
          if (state.offline) toast("success", "已重新连接服务");
          state.offline = false;
          return;
        }
        if (!state.offline) toast("error", "无法连接服务，请确认 dnshe-go 正在运行");
        state.offline = true;
        $("sync-pill").className = "sync-pill is-bad";
        $("sync-pill-text").textContent = "连接断开";
        $("state").textContent = "连接断开";
        $("state-detail").textContent = "无法获取运行状态，正在自动重试…";
        document.getElementById("hero").classList.add("is-bad");
      }

      function setHeroState(kind) {
        var hero = $("hero");
        hero.classList.toggle("is-bad", kind === "bad");
        hero.classList.toggle("is-running", kind === "running");
        hero.classList.toggle("is-idle", kind === "idle");
      }

      function applySync(sync) {
        sync = sync || {};
        var running = sync.running === true;
        var error = String(sync.last_error || "").trim();
        var done = !!sync.last_run_ended_at;
        var kind = "idle";
        var stateText = "等待首次同步";
        var pillText = "等待同步";
        var pillClass = "sync-pill is-idle";
        var detail = "保存配置后会自动开始第一次同步";
        var active = state.activeProvider;
        var showRun = done && active;

        if (running) {
          kind = "running";
          stateText = "同步中";
          pillText = "正在同步";
          pillClass = "sync-pill is-running";
          detail = "正在读取 IPv6 并更新已启用的服务商…";
        } else if (!active) {
          stateText = "待配置";
          pillText = "待配置";
          detail = "填写服务商凭据和域名并保存，即可开始首次同步";
        } else if (error) {
          kind = "bad";
          stateText = "需要关注";
          pillText = "同步异常";
          pillClass = "sync-pill is-bad";
          detail = error;
        } else if (done) {
          kind = "ok";
          stateText = "运行正常";
          pillText = "运行正常";
          pillClass = "sync-pill is-on";
          detail = "所有已启用服务商的记录均已检查完成";
        }

        setHeroState(kind);
        $("state").textContent = stateText;
        $("state-detail").textContent = detail;
        $("state-detail").title = detail;
        $("sync-pill").className = pillClass;
        $("sync-pill-text").textContent = pillText;

        var ip = sync.current_ipv6 || "";
        $("ipv6").textContent = ip || "--";
        $("source-current-ip").textContent = ip || "--";
        $("copy-ip").disabled = !ip;
        $("copy-ip").setAttribute("data-ip", ip);
        $("last-run").textContent = showRun ? timeAgo(sync.last_run_ended_at) : "--";
        $("last-run-abs").textContent = showRun ? formatAbsolute(sync.last_run_ended_at) : "尚未同步";
        $("last-run-abs").title = showRun ? formatAbsolute(sync.last_run_ended_at) : "";
        $("duration").textContent = showRun && typeof sync.last_duration_ms === "number" && sync.last_duration_ms >= 0 ? sync.last_duration_ms + " ms" : "--";

        state.results = Array.isArray(sync.results) ? sync.results : [];
        renderResults();
      }

      var RESULT_TEXT = { unchanged: "未变化", updated: "已更新", created: "已创建", failed: "失败" };

      function providerKey(name) {
        var value = String(name || "").toLowerCase();
        if (value === "cloudflare") return "cloudflare";
        if (value === "dnshe") return "dnshe";
        return "other";
      }

      function statusTag(status) {
        var key = String(status || "unknown");
        return '<span class="tag ' + esc(key) + '">' + esc(RESULT_TEXT[key] || key) + '</span>';
      }

      function renderResults() {
        var results = state.results || [];
        var success = results.filter(function (item) { return item.status !== "failed"; }).length;
        var failed = results.filter(function (item) { return item.status === "failed"; }).length;
        $("count-all").textContent = String(results.length);
        $("count-success").textContent = String(success);
        $("count-failed").textContent = String(failed);

        Array.prototype.forEach.call(document.querySelectorAll(".filter"), function (button) {
          var active = button.getAttribute("data-filter") === state.filter;
          button.classList.toggle("active", active);
          button.setAttribute("aria-selected", active ? "true" : "false");
        });

        var filtered = results.filter(function (item) {
          if (state.filter === "success") return item.status !== "failed";
          if (state.filter === "failed") return item.status === "failed";
          return true;
        });

        var box = $("results");
        if (filtered.length === 0) {
          var title = "还没有同步结果";
          var subtitle = "保存配置或点击“立即同步”后，这里会显示每个域名的处理结果。";
          if (results.length > 0 && state.filter === "failed") {
            title = "没有失败的记录";
            subtitle = "所有已启用服务商目前均同步成功。";
          } else if (results.length > 0 && state.filter === "success") {
            title = "没有成功的记录";
            subtitle = "切换到“全部”查看失败详情。";
          }
          box.innerHTML = '<div class="empty-state">' + icon("list") + '<strong>' + title + '</strong><p>' + subtitle + '</p></div>';
          return;
        }

        box.innerHTML = filtered.map(function (item) {
          var status = item.status || "unknown";
          var provider = item.provider || "未知服务商";
          var key = providerKey(provider);
          var ip = item.ip || "";
          var oldIP = item.old_ip || "";
          var meta;
          if (status === "failed") {
            meta = '<div class="result-error">' + esc(item.message || "同步失败，请查看运行日志") + '</div>';
          } else if (oldIP && oldIP !== ip) {
            meta = '<div class="result-meta"><span class="mono">' + esc(oldIP) + '</span><span class="arrow">→</span><span class="mono">' + esc(ip) + '</span></div>';
          } else {
            meta = '<div class="result-meta"><span class="mono">' + esc(ip || "--") + '</span></div>';
          }
          var logo = key === "cloudflare" ? "cloud" : key === "dnshe" ? "globe" : "dns";
          return '<div class="result-row">' +
            '<span class="result-logo ' + key + '">' + icon(logo) + '</span>' +
            '<div class="result-main">' +
              '<div class="result-title">' +
                '<span class="result-domain">' + esc(item.domain || "--") + '</span>' +
                statusTag(status) +
                '<span class="provider-name">' + esc(provider) + '</span>' +
              '</div>' +
              meta +
            '</div>' +
            '<div class="result-side">' +
              '<span class="record-badge">' + esc(item.record_type || "AAAA") + '</span>' +
              '<span title="' + esc(formatAbsolute(item.time)) + '">' + esc(timeAgo(item.time)) + '</span>' +
            '</div>' +
          '</div>';
        }).join("");
      }

      function renderLogs(entries) {
        state.logs = Array.isArray(entries) ? entries : [];
        $("log-count").textContent = String(state.logs.length);
        var box = $("logs");
        if (state.logs.length === 0) {
          box.innerHTML = '<div class="logs-empty">' + icon("terminal") + '<span>暂无日志记录</span></div>';
          return;
        }
        var nearBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 90;
        box.innerHTML = state.logs.map(function (entry) {
          var level = String(entry.level || "INFO").toUpperCase();
          return '<div class="log-line">' +
            '<span class="log-time">' + esc(entry.time) + '</span>' +
            '<span class="log-level ' + esc(level) + '">' + esc(level) + '</span>' +
            '<span class="log-msg">' + esc(entry.message) + '</span>' +
          '</div>';
        }).join("");
        if (nearBottom) box.scrollTop = box.scrollHeight;
      }

      async function refresh(options) {
        options = options || {};
        if (state.polling) return;
        if (document.hidden && !options.populate) return;
        state.polling = true;
        try {
          var res = await fetch("/api/status", { cache: "no-store" });
          if (!res.ok) throw new Error("HTTP " + res.status);
          var data = await res.json();
          if (data.config && (options.populate || !state.loaded || !state.dirty)) {
            fillConfig(data.config);
            state.loaded = true;
            state.dirty = false;
          }
          applySync(data.sync || {});
          renderLogs(data.logs || []);
          if (data.config_path) {
            $("config-path").textContent = data.config_path;
            $("config-path").title = data.config_path;
          }
          setConnection(true);
        } catch (err) {
          setConnection(false);
        } finally {
          state.polling = false;
        }
      }

      async function save() {
        if (state.saving) return;
        var cfg = readConfig();
        var problems = validateBeforeSave(cfg);
        showAlert(problems);
        if (problems.length > 0) {
          toast("error", "配置还不完整，请检查 " + problems.length + " 项问题");
          return;
        }
        state.saving = true;
        var button = $("save");
        button.disabled = true;
        button.classList.add("loading");
        try {
          var res = await fetch("/api/config", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(cfg)
          });
          var data = await res.json().catch(function () { return {}; });
          if (!res.ok || !data.ok) {
            if (Array.isArray(data.problems) && data.problems.length > 0) showAlert(data.problems);
            throw new Error(data.msg || "保存失败");
          }
          $("dnshe-api-key").value = "";
          $("dnshe-api-secret").value = "";
          $("cloudflare-api-token").value = "";
          state.dirty = false;
          button.classList.remove("is-dirty");
          hideAlert();
          toast("success", "配置已保存，正在同步");
          await refresh({ populate: true });
        } catch (err) {
          toast("error", "保存失败：" + (err && err.message ? err.message : String(err)));
        } finally {
          state.saving = false;
          button.disabled = false;
          button.classList.remove("loading");
        }
      }

      async function runNow() {
        var button = $("run");
        if (button.disabled) return;
        button.disabled = true;
        button.classList.add("spinning");
        try {
          var res = await fetch("/api/run", { method: "POST" });
          if (!res.ok) throw new Error("HTTP " + res.status);
          toast("info", "已触发同步，结果会自动刷新");
          setTimeout(function () { refresh(); }, 700);
          setTimeout(function () { refresh(); }, 1800);
          setTimeout(function () { refresh(); }, 3600);
        } catch (err) {
          toast("error", "触发同步失败");
        } finally {
          setTimeout(function () {
            button.disabled = false;
            button.classList.remove("spinning");
          }, 1200);
        }
      }

      async function clearLogs() {
        try {
          var res = await fetch("/api/logs/clear", { method: "POST" });
          if (!res.ok) throw new Error("HTTP " + res.status);
          state.logs = [];
          renderLogs([]);
          toast("success", "日志已清空");
        } catch (err) {
          toast("error", "清空日志失败");
        }
      }

      function openDrawer() {
        $("logs-drawer").classList.add("open");
        $("logs-backdrop").classList.add("open");
        $("logs-drawer").setAttribute("aria-hidden", "false");
        document.body.classList.add("drawer-open");
        setTimeout(function () { $("close-logs").focus(); }, 90);
        var box = $("logs");
        box.scrollTop = box.scrollHeight;
        refresh();
      }

      function closeDrawer() {
        $("logs-drawer").classList.remove("open");
        $("logs-backdrop").classList.remove("open");
        $("logs-drawer").setAttribute("aria-hidden", "true");
        document.body.classList.remove("drawer-open");
        $("open-logs").focus();
      }

      async function copyIP() {
        var ip = $("copy-ip").getAttribute("data-ip") || "";
        if (!ip) {
          toast("info", "当前还没有可复制的 IPv6 地址");
          return;
        }
        try {
          if (navigator.clipboard && navigator.clipboard.writeText) {
            await navigator.clipboard.writeText(ip);
          } else {
            var area = document.createElement("textarea");
            area.value = ip;
            area.style.position = "fixed";
            area.style.opacity = "0";
            document.body.appendChild(area);
            area.select();
            document.execCommand("copy");
            area.remove();
          }
          var button = $("copy-ip");
          button.classList.add("copied");
          setTimeout(function () { button.classList.remove("copied"); }, 1400);
          toast("success", "IPv6 地址已复制");
        } catch (err) {
          toast("error", "复制失败，请手动选择地址");
        }
      }

      function setupTheme() {
        var button = $("theme-toggle");
        function apply(theme) {
          document.documentElement.setAttribute("data-theme", theme);
          try { localStorage.setItem("dnshe-go-theme", theme); } catch (err) {}
          var label = theme === "dark" ? "切换到浅色主题" : "切换到深色主题";
          button.setAttribute("aria-label", label);
          button.title = label;
        }
        apply(document.documentElement.getAttribute("data-theme") || "dark");
        button.addEventListener("click", function () {
          apply(document.documentElement.getAttribute("data-theme") === "dark" ? "light" : "dark");
        });
      }

      function setupReveal(buttonId, inputId) {
        var button = $(buttonId);
        var input = $(inputId);
        input.addEventListener("input", function () {
          input.removeAttribute("data-revealed");
        });
        button.addEventListener("click", async function () {
          if (input.type === "text") {
            input.type = "password";
            if (input.getAttribute("data-revealed") === "true") {
              input.value = "";
              input.removeAttribute("data-revealed");
            }
            button.innerHTML = icon("eye");
            button.setAttribute("aria-label", "显示完整密钥");
            button.title = "显示完整密钥";
            return;
          }
          if (!input.value && input.getAttribute("data-saved") !== "true") return;
          if (!input.value) {
            button.disabled = true;
            try {
              var res = await fetch("/api/secret?id=" + encodeURIComponent(inputId), { cache: "no-store" });
              var data = await res.json().catch(function () { return {}; });
              if (!res.ok || !data.ok) throw new Error(data.msg || "读取失败");
              if (!data.value) {
                toast("error", "未找到已保存的密钥");
                return;
              }
              input.value = data.value;
              input.setAttribute("data-revealed", "true");
            } catch (err) {
              toast("error", "读取密钥失败：" + (err && err.message ? err.message : String(err)));
              return;
            } finally {
              button.disabled = false;
            }
          }
          input.type = "text";
          button.innerHTML = icon("eye-off");
          button.setAttribute("aria-label", "隐藏密钥");
          button.title = "隐藏密钥";
        });
      }

      function onFormChange(event) {
        if (event.target.matches("input, select, textarea")) markDirty();
      }

      document.querySelector("main").addEventListener("input", onFormChange);
      document.querySelector("main").addEventListener("change", onFormChange);

      ["dnshe-domains", "cloudflare-domains", "ipv6-urls"].forEach(setupChips);
      setupReveal("toggle-dnshe-key", "dnshe-api-key");
      setupReveal("toggle-dnshe-secret", "dnshe-api-secret");
      setupReveal("toggle-cloudflare-token", "cloudflare-api-token");

      Array.prototype.forEach.call(document.querySelectorAll(".seg-btn[data-source]"), function (button) {
        button.addEventListener("click", function () { setSourceMode(button.getAttribute("data-source")); });
      });

      Array.prototype.forEach.call(document.querySelectorAll(".preset"), function (button) {
        button.addEventListener("click", function () {
          $(button.getAttribute("data-target")).value = button.getAttribute("data-value");
          markDirty();
        });
      });

      Array.prototype.forEach.call(document.querySelectorAll(".filter"), function (button) {
        button.addEventListener("click", function () {
          state.filter = button.getAttribute("data-filter") || "all";
          renderResults();
        });
      });

      $("save").addEventListener("click", save);
      $("run").addEventListener("click", runNow);
      $("refresh").addEventListener("click", async function () {
        var button = $("refresh");
        button.classList.add("spinning");
        await refresh({ populate: true });
        button.classList.remove("spinning");
      });
      $("open-logs").addEventListener("click", openDrawer);
      $("close-logs").addEventListener("click", closeDrawer);
      $("logs-backdrop").addEventListener("click", closeDrawer);
      $("clear-logs").addEventListener("click", clearLogs);
      $("alert-close").addEventListener("click", hideAlert);
      $("copy-ip").addEventListener("click", copyIP);
      $("refresh-interfaces").addEventListener("click", function () { loadInterfaces(null, true); });

      document.addEventListener("keydown", function (event) {
        if (event.key === "Escape" && $("logs-drawer").classList.contains("open")) closeDrawer();
        if ((event.metaKey || event.ctrlKey) && String(event.key).toLowerCase() === "s") {
          event.preventDefault();
          save();
        }
      });
      document.addEventListener("visibilitychange", function () {
        if (!document.hidden) refresh();
      });

      setupTheme();
      refresh({ populate: true });
      setInterval(function () { refresh(); }, 3000);
    })();
