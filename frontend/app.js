const state = {
  inventory: [],
  orders: [],
  dashboard: {},
  isExporting: false,
  exportHistory: [],
};

const statusText = {
  reserved: "待出库",
  outbound: "已出库",
  returned: "待结算",
  settled: "已结算",
  canceled: "已取消",
};

const money = new Intl.NumberFormat("zh-CN", { style: "currency", currency: "CNY" });

document.addEventListener("DOMContentLoaded", () => {
  const start = new Date();
  const end = new Date();
  end.setDate(end.getDate() + 2);
  document.querySelector("[name=startDate]").valueAsDate = start;
  document.querySelector("[name=endDate]").valueAsDate = end;

  const exportStart = new Date();
  exportStart.setDate(exportStart.getDate() - 30);
  const exportEnd = new Date();
  exportEnd.setDate(exportEnd.getDate() + 30);
  document.getElementById("exportStartDate").valueAsDate = exportStart;
  document.getElementById("exportEndDate").valueAsDate = exportEnd;

  document.getElementById("refreshBtn").addEventListener("click", loadOverview);
  document.getElementById("statusFilter").addEventListener("change", renderOrders);
  document.getElementById("orderForm").addEventListener("submit", createOrder);
  document.getElementById("exportBtn").addEventListener("click", exportOrders);

  loadOverview();
  loadExportHistory();
});

async function loadOverview() {
  const data = await request("/api/overview");
  state.inventory = data.inventory;
  state.orders = data.orders;
  state.dashboard = data.dashboard;
  renderMetrics();
  renderInventoryPicker();
  renderOrders();
}

function renderMetrics() {
  const metrics = [
    ["进行中订单", state.dashboard.activeOrders || 0],
    ["待结算订单", state.dashboard.toSettle || 0],
    ["应收金额", money.format(state.dashboard.monthlyDue || 0)],
    ["占用押金", money.format(state.dashboard.depositHeld || 0)],
  ];
  document.getElementById("metrics").innerHTML = metrics.map(([label, value]) => `
    <article class="metric"><span>${label}</span><strong>${value}</strong></article>
  `).join("");
}

function renderInventoryPicker() {
  document.getElementById("inventoryPicker").innerHTML = state.inventory.map(item => `
    <div class="equip-row">
      <div>
        <strong>${item.name}</strong>
        <small>可用 ${item.available}/${item.stock}，日租 ${money.format(item.dailyRate)}</small>
      </div>
      <input type="number" min="0" max="${item.available}" value="0" data-equipment="${item.id}" aria-label="${item.name} 数量">
    </div>
  `).join("");
}

function renderOrders() {
  const filter = document.getElementById("statusFilter").value;
  const orders = filter ? state.orders.filter(order => order.status === filter) : state.orders;
  document.getElementById("orders").innerHTML = orders.map(order => {
    const items = order.lines.map(line => {
      const equipment = state.inventory.find(item => item.id === line.equipmentId);
      return `<li>${equipment ? equipment.name : line.equipmentId} × ${line.quantity}</li>`;
    }).join("");
    const events = order.events.slice(-4).reverse().map(event => `<li>${event.action}：${event.note}</li>`).join("");
    return `
      <article class="order">
        <div class="order-head">
          <div>
            <h3>${order.id} · ${order.clientName}</h3>
            <p>${order.eventName}｜${order.startDate} 至 ${order.endDate}</p>
          </div>
          <span class="status">${statusText[order.status] || order.status}</span>
        </div>
        <div class="summary">
          <div><span>应收</span><strong>${money.format(order.payableAmount)}</strong></div>
          <div><span>押金</span><strong>${money.format(order.deposit)}</strong></div>
          <div><span>损耗</span><strong>${money.format(order.damageFee)}</strong></div>
          <div><span>退还</span><strong>${money.format(order.refundAmount)}</strong></div>
        </div>
        <ul class="items">${items}</ul>
        <ul class="events">${events}</ul>
        <div class="actions">${renderActions(order)}</div>
      </article>
    `;
  }).join("") || `<p>没有符合条件的订单。</p>`;
}

function renderActions(order) {
  const actions = [];
  if (order.status === "reserved") {
    actions.push(`<button class="secondary" onclick="outbound('${order.id}')">确认出库</button>`);
    actions.push(`<button class="danger" onclick="cancelOrder('${order.id}')">取消订单</button>`);
  }
  if (order.status === "outbound") {
    actions.push(`<button class="secondary" onclick="returnOrder('${order.id}')">登记归还</button>`);
    actions.push(`<button class="danger" onclick="cancelOrder('${order.id}')">取消并回滚库存</button>`);
  }
  if (order.status === "returned") {
    actions.push(`<button class="primary" onclick="settleOrder('${order.id}')">完成结算</button>`);
  }
  return actions.join("");
}

async function createOrder(event) {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  const lines = [...document.querySelectorAll("[data-equipment]")]
    .map(input => ({ equipmentId: input.dataset.equipment, quantity: Number(input.value) }))
    .filter(line => line.quantity > 0);
  await request("/api/orders", {
    method: "POST",
    body: JSON.stringify({
      clientName: form.get("clientName"),
      eventName: form.get("eventName"),
      startDate: form.get("startDate"),
      endDate: form.get("endDate"),
      deposit: Number(form.get("deposit")),
      transportFee: Number(form.get("transportFee")),
      setupFee: Number(form.get("setupFee")),
      discount: Number(form.get("discount")),
      lines,
    }),
  });
  toast("订单已创建，刷新后仍会保留。");
  event.currentTarget.reset();
  loadOverview();
}

async function outbound(id) {
  await request(`/api/orders/${id}/outbound`, { method: "POST" });
  toast("已出库，库存已扣减。");
  loadOverview();
}

async function returnOrder(id) {
  const order = state.orders.find(item => item.id === id);
  const damaged = [];
  for (const line of order.lines) {
    const equipment = state.inventory.find(item => item.id === line.equipmentId);
    const value = prompt(`${equipment ? equipment.name : line.equipmentId} 损坏数量，订单数量 ${line.quantity}`, "0");
    const quantity = Number(value || 0);
    if (quantity > 0) damaged.push({ equipmentId: line.equipmentId, quantity });
  }
  const actualReturn = prompt("实际归还日期，晚于结束日期会产生逾期费", new Date().toISOString().slice(0, 10));
  await request(`/api/orders/${id}/return`, {
    method: "POST",
    body: JSON.stringify({ damagedItems: damaged, actualReturn, note: "前端登记归还" }),
  });
  toast("归还已登记，库存已恢复并重算损耗/逾期。");
  loadOverview();
}

async function settleOrder(id) {
  const note = prompt("结算备注", "财务确认应收和押金退还");
  await request(`/api/orders/${id}/settle`, { method: "POST", body: JSON.stringify({ note }) });
  toast("订单已结算。");
  loadOverview();
}

async function cancelOrder(id) {
  const fee = Number(prompt("取消费，不能超过押金", "300") || 0);
  const reason = prompt("取消原因", "客户调整活动计划");
  await request(`/api/orders/${id}/cancel`, { method: "POST", body: JSON.stringify({ fee, reason }) });
  toast("订单已取消，已出库订单会恢复库存。");
  loadOverview();
}

async function request(url, options = {}) {
  const response = await fetch(url, {
    headers: { "Content-Type": "application/json" },
    ...options,
  });
  const data = await response.json();
  if (!response.ok) {
    toast(data.error || "请求失败");
    throw new Error(data.error || "request failed");
  }
  return data;
}

function toast(message) {
  const box = document.getElementById("toast");
  box.textContent = message;
  box.hidden = false;
  clearTimeout(window.toastTimer);
  window.toastTimer = setTimeout(() => {
    box.hidden = true;
  }, 2600);
}

async function loadExportHistory() {
  try {
    const data = await request("/api/export/history", { method: "GET" });
    state.exportHistory = data.recentExports || [];
    renderExportHistory();
    if (data.isExporting && !state.isExporting) {
      setExportButtonLoading(true);
      state.isExporting = true;
      toast("正在生成，请稍候...");
      startExportStatusPolling();
    } else if (!data.isExporting && state.isExporting) {
      setExportButtonLoading(false);
      state.isExporting = false;
    }
  } catch (e) {
    console.warn("加载导出历史失败", e);
  }
}

function renderExportHistory() {
  const list = document.getElementById("exportHistoryList");
  if (!state.exportHistory || state.exportHistory.length === 0) {
    list.innerHTML = '<li class="empty">暂无导出记录</li>';
    return;
  }
  list.innerHTML = state.exportHistory.map(item => {
    const statusLabel = item.status ? statusText[item.status] || item.status : "全部状态";
    const time = formatDateTime(item.exportedAt);
    return `<li>
      <div class="history-time">${time}</div>
      <div class="history-detail">
        ${item.startDate} 至 ${item.endDate} · ${statusLabel} · ${item.recordCount} 条
      </div>
    </li>`;
  }).join("");
}

function formatDateTime(isoString) {
  if (!isoString) return "";
  const d = new Date(isoString);
  if (isNaN(d.getTime())) return isoString;
  const pad = n => n.toString().padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

let exportStatusPollTimer = null;

function startExportStatusPolling() {
  if (exportStatusPollTimer) return;
  exportStatusPollTimer = setInterval(async () => {
    try {
      const data = await request("/api/export/history", { method: "GET" });
      if (!data.isExporting) {
        stopExportStatusPolling();
        setExportButtonLoading(false);
        state.isExporting = false;
        state.exportHistory = data.recentExports || [];
        renderExportHistory();
        toast("导出完成");
      }
    } catch (e) {
      console.warn("轮询导出状态失败", e);
    }
  }, 1500);
}

function stopExportStatusPolling() {
  if (exportStatusPollTimer) {
    clearInterval(exportStatusPollTimer);
    exportStatusPollTimer = null;
  }
}

function setExportButtonLoading(isLoading) {
  const btn = document.getElementById("exportBtn");
  if (!btn) return;
  if (isLoading) {
    btn.disabled = true;
    btn.dataset.originalText = btn.textContent;
    btn.textContent = "正在生成...";
  } else {
    btn.disabled = false;
    if (btn.dataset.originalText) {
      btn.textContent = btn.dataset.originalText;
    } else {
      btn.textContent = "导出 CSV";
    }
  }
}

async function exportOrders() {
  if (state.isExporting) {
    toast("正在生成，请稍候...");
    return;
  }

  const startDate = document.getElementById("exportStartDate").value;
  const endDate = document.getElementById("exportEndDate").value;
  const status = document.getElementById("exportStatusFilter").value;

  if (!startDate || !endDate) {
    toast("请选择开始和结束日期");
    return;
  }

  if (new Date(startDate) > new Date(endDate)) {
    toast("开始日期不能晚于结束日期");
    return;
  }

  state.isExporting = true;
  setExportButtonLoading(true);
  stopExportStatusPolling();

  let serverSaysExporting = false;

  try {
    const response = await fetch("/api/export/orders", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ startDate, endDate, status }),
    });

    if (!response.ok) {
      if (response.status === 409) {
        serverSaysExporting = true;
        toast("正在生成，请稍候...");
        startExportStatusPolling();
        return;
      }
      let errMsg = "导出失败";
      try {
        const err = await response.json();
        errMsg = err.error || errMsg;
      } catch (_) {}
      throw new Error(errMsg);
    }

    const blob = await response.blob();
    const url = window.URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    const filename = response.headers.get("Content-Disposition")?.match(/filename=(.+)/)?.[1] || `订单导出_${startDate}_${endDate}.csv`;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    window.URL.revokeObjectURL(url);

    toast("导出完成");
    await loadExportHistory();
  } catch (e) {
    if (e.message === "正在生成" || e.message === "正在生成，请稍候...") {
      toast("正在生成，请稍候...");
    } else {
      toast(e.message || "导出失败");
    }
  } finally {
    if (!serverSaysExporting) {
      state.isExporting = false;
      setExportButtonLoading(false);
      stopExportStatusPolling();
    }
  }
}
