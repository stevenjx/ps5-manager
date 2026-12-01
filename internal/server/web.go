package server

import (
	"net/http"
)

func (*ServerHandler) handleWebIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 禁止浏览器缓存 index，确保代码改动立刻生效
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Write(indexHTMLBytes)
}

const indexHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <meta name="theme-color" content="#07090e">
  <title>Games Manager</title>
  <!-- 自托管样式，完全摆脱 cdn.tailwindcss.com -->
  <link rel="stylesheet" href="/static/style.css?v=28">
  <link rel="icon" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 100 100'%3E%3Crect width='100' height='100' rx='20' fill='%230070d1'/%3E%3Ctext x='50' y='66' text-anchor='middle' font-size='52' font-weight='900' fill='white' font-family='sans-serif'%3EP%3C/text%3E%3C/svg%3E">
</head>
<body onclick="closeContextMenu()">

  <!-- 头部导航（两行：上行 品牌/搜索/设备，下行 平台/视图/操作） -->
  <header class="app-header">
    <div class="header-top">
      <div class="brand">Games Manager</div>
      <input id="searchInput" type="text" placeholder="搜索游戏名称、TitleID、地区..." class="search-input">

      <div class="device-area">
        <div class="device-pill">
          <select id="discoveredSelect" onchange="applySelectedHost(this.value)" class="device-select">
            <option value="">在线设备 (0)</option>
          </select>
          <button onclick="scanDevices()" title="重新扫描 PS5" class="icon-btn">
            <svg id="scanIcon" viewBox="0 0 24 24">
              <path d="M12 4V1L8 5l4 4V6c3.31 0 6 2.69 6 6 0 1.01-.25 1.97-.7 2.8l1.46 1.46A7.93 7.93 0 0 0 20 12c0-4.42-3.58-8-8-8zm0 14c-3.31 0-6-2.69-6-6 0-1.01.25-1.97.7-2.8L5.24 7.74A7.93 7.93 0 0 0 4 12c0 4.42 3.58 8 8 8v3l4-4-4-4v3z"/>
            </svg>
          </button>
        </div>
        <input id="ps5IpInput" type="text" placeholder="PS5 IP (如 192.168.1.100)" class="ps5-ip-input">
      </div>
    </div>

    <div class="header-bottom">
      <div class="filter-tabs">
        <button onclick="setFilter('PS5')" id="filter-PS5" class="filter-tab active">PS5</button>
        <button onclick="setFilter('PS4')" id="filter-PS4" class="filter-tab">PS4</button>
      </div>

      <div class="filter-tabs" title="切换卡片显示样式">
        <button onclick="setViewMode('cover')" id="view-cover" class="filter-tab active">封面</button>
        <button onclick="setViewMode('icon')" id="view-icon" class="filter-tab">图标</button>
      </div>

      <div class="header-actions">
        <a href="/tv" target="_blank" rel="noopener" class="btn btn-tv" title="打开手柄驱动的大屏界面">▶ TV 大屏模式</a>
        <button onclick="triggerScan()" class="btn btn-primary">重新扫描</button>
        <button onclick="openSettings('storage')" class="btn btn-secondary">设置</button>
      </div>
    </div>
  </header>

  <!-- 主卡片网格 -->
  <main class="app-main">
    <div id="grid" class="game-grid"></div>
  </main>

  <!-- 隐藏的封面上传 Input -->
  <input type="file" id="coverFileInput" class="hidden" accept="image/png,image/jpeg,image/webp" onchange="handleCoverFileSelected(this)">

  <!-- 右键上下文菜单 -->
  <div id="contextMenu" class="context-menu hidden">
    <button onclick="menuShowDetail()" class="context-menu-item">📖 查看详情</button>
    <button onclick="menuScrapeGame()" class="context-menu-item">✨ 重新刮削元数据</button>
    <div class="context-menu-divider"></div>
    <button onclick="menuUploadCover()" class="context-menu-item">📤 更换封面</button>
    <button onclick="menuSGDB()" class="context-menu-item">🖼️ SteamGridDB 搜索封面</button>
    <button onclick="menuFetchOnlineCover()" class="context-menu-item">🌐 在线获取封面</button>
    <button onclick="menuDeleteCover()" class="context-menu-item">🗑️ 删除封面</button>
    <div class="context-menu-divider"></div>
    <button onclick="menuDeleteGame()" class="context-menu-item is-danger">🗑️ 删除游戏记录</button>
  </div>

  <!-- 游戏详情模态框（元数据） -->
  <div id="gameModal" class="modal-overlay is-top hidden" onclick="if(event.target===this)closeGameModal()">
    <div class="modal modal-lg detail-modal">
      <div class="detail-hero" id="detailHero">
        <div class="detail-hero-scrim"></div>
        <button onclick="closeGameModal()" class="modal-close detail-close">✕</button>
        <div class="detail-head">
          <img id="detailCover" class="detail-cover" alt="" src="">
          <div class="detail-headinfo">
            <div class="detail-badges" id="detailBadges"></div>
            <h2 id="detailNameCN" class="detail-name-cn"></h2>
            <div id="detailNameOfficial" class="detail-name-official"></div>
            <div id="detailFacts" class="detail-facts"></div>
            <div id="detailActions" class="detail-actions"></div>
          </div>
        </div>
      </div>
      <div class="detail-body">
        <!-- 画廊：横向连续预览，一屏露出 2 张多一点，点箭头左右翻 -->
        <div id="detailMediaWrap" class="dg-wrap" style="display:none">
          <div class="dg-viewport">
            <div class="dg-track" id="dgTrack"></div>
            <button class="dg-nav is-prev" onclick="dgStep(-1)" aria-label="向左">‹</button>
            <button class="dg-nav is-next" onclick="dgStep(1)" aria-label="向右">›</button>
          </div>
          <div class="dg-footer">
            <div class="dg-dots" id="dgDots"></div>
            <span class="dg-idx" id="dgIdx"></span>
          </div>
        </div>

        <h4 class="detail-section-title">游戏简介</h4>
        <div id="detailSummary" class="detail-summary"></div>
      </div>
    </div>
  </div>

  <!-- SteamGridDB 手动选图（自动匹配不到时的兜底） -->
  <div id="sgdbModal" class="modal-overlay is-top hidden" onclick="if(event.target===this)closeSGDBModal()">
    <div class="modal modal-md sgdb-modal">
      <div class="modal-header">
        <h3><span>SteamGridDB 封面</span></h3>
        <button onclick="closeSGDBModal()" class="modal-close">✕</button>
      </div>
      <div class="modal-body">
        <div class="modal-input-row">
          <input id="sgdbQuery" type="text" placeholder="输入游戏名称，例如 Stellar Blade（英文命中率更高）"
                 onkeydown="if(event.key==='Enter')sgdbSearch()">
          <button onclick="sgdbSearch()" class="btn btn-primary">搜索</button>
        </div>
        <div id="sgdbGames" class="sgdb-games"></div>
        <div id="sgdbGrids" class="sgdb-grids"></div>
      </div>
      <div class="modal-actions">
        <span id="sgdbHint" class="field-hint"></span>
        <button onclick="closeSGDBModal()" class="btn btn-ghost">关闭</button>
      </div>
    </div>
  </div>

  <!-- DLC 详情模态框 -->
  <div id="dlcModal" class="modal-overlay is-top hidden" onclick="if(event.target===this)closeDLCModal()">
    <div class="modal modal-sm">
      <div class="modal-header">
        <div class="title-row">
          <span class="name" id="dlcModalGameTitle">游戏 DLC 清单</span>
          <span id="dlcModalTitleId" class="titleid"></span>
        </div>
        <button onclick="closeDLCModal()" class="modal-close">✕</button>
      </div>
      <div id="dlcModalList" class="modal-body dlc-list">
        <div class="empty-state">正在加载 DLC...</div>
      </div>
      <div class="dlc-summary">
        <div style="display:flex; justify-content:space-between; align-items:center;">
          <span id="dlcModalSummary">共 0 个追加内容</span>
          <button onclick="closeDLCModal()" class="btn btn-ghost">关闭</button>
        </div>
      </div>
    </div>
  </div>

  <!-- 安装进度模态框 -->
  <div id="installModal" class="modal-overlay is-top hidden" onclick="if(event.target===this)closeInstallModal()">
    <div class="modal modal-md">
      <div class="modal-header">
        <div class="title-row">
          <span class="name" id="installTitle">正在安装…</span>
        </div>
        <button onclick="closeInstallModal()" class="modal-close">✕</button>
      </div>
      <input type="hidden" id="installTaskId" value="">
      <div id="installList" class="modal-body install-list" style="max-height:52vh;">
        <div class="empty-state">正在下发安装任务…</div>
      </div>
      <div class="dlc-summary">
        <div style="display:flex; justify-content:space-between; align-items:center; gap:12px;">
          <span id="installSummary"></span>
          <button id="installCloseBtn" onclick="closeInstallModal()" class="btn btn-ghost" disabled>关闭</button>
        </div>
      </div>
    </div>
  </div>

  <!-- 设置：存储目录 / NAS 设备 / 元数据刮削 -->
  <div id="settingsModal" class="modal-overlay hidden" onclick="if(event.target===this)closeSettingsModal()">
    <div class="modal settings-modal">
      <div class="modal-header">
        <div class="settings-tabs">
          <button class="settings-tab is-active" data-tab="storage" onclick="switchSettingsTab('storage')">存储目录</button>
          <button class="settings-tab" data-tab="nas" onclick="switchSettingsTab('nas')">NAS 设备</button>
          <button class="settings-tab" data-tab="meta" onclick="switchSettingsTab('meta')">元数据刮削</button>
          <button class="settings-tab" data-tab="general" onclick="switchSettingsTab('general')">常规</button>
        </div>
        <button onclick="closeSettingsModal()" class="modal-close">✕</button>
      </div>

      <div class="modal-body">
        <!-- 存储目录 -->
        <div id="tab-storage" class="settings-panel">
          <div class="panel-head">
            <span class="field-hint">扫描这些目录下的 .pkg 文件（PS5 / PS4 本体、补丁与 DLC）。</span>
            <button onclick="addCustomDirInput('')" class="btn-add-dir">+ 添加目录</button>
          </div>
          <div class="modal-section">
            <label class="modal-label">PS5 游戏目录</label>
            <div class="modal-input-row">
              <input id="modalPs5Dir" type="text" placeholder="/mnt/nas/PS5GAMES 或本地绝对路径">
              <button onclick="openFolderPicker('modalPs5Dir')" class="btn btn-secondary">选择路径</button>
            </div>
          </div>
          <div class="modal-section">
            <label class="modal-label">PS4 游戏目录</label>
            <div class="modal-input-row">
              <input id="modalPs4Dir" type="text" placeholder="/packages/ps4 或本地绝对路径">
              <button onclick="openFolderPicker('modalPs4Dir')" class="btn btn-secondary">选择路径</button>
            </div>
          </div>
          <div id="customDirsContainer" class="custom-dirs"></div>
          <div class="modal-actions">
            <button onclick="closeSettingsModal()" class="btn btn-ghost">取消</button>
            <button onclick="saveSettingsModal()" class="btn btn-primary">保存配置</button>
          </div>
        </div>

        <!-- NAS 设备 -->
        <div id="tab-nas" class="settings-panel hidden">
          <div class="panel-head">
            <span class="field-hint">已连接 = 当前挂载着的网络共享。扫描会探测局域网内开着 SMB / NFS / AFP 的设备（约几秒）。</span>
            <button onclick="scanNAS()" class="btn btn-secondary">扫描局域网</button>
          </div>
          <div id="nasList" class="nas-list"><div class="empty-state">正在读取…</div></div>
        </div>

        <!-- 元数据刮削 -->
        <div id="tab-meta" class="settings-panel hidden">
          <div class="modal-section">
            <label class="modal-label">数据源</label>
            <label class="meta-check"><input type="checkbox" id="metaEnabled"> 启用在线刮削</label>
            <label class="meta-check"><input type="checkbox" id="metaBangumi"> Bangumi（免 Key，中文名 / 中文简介）</label>
            <label class="meta-check"><input type="checkbox" id="metaSteam"> Steam 商店（免 Key，中文名可搜 · 游戏内截图 · 中文名转英文名）</label>
          </div>

          <div class="modal-section">
            <label class="modal-label">SteamGridDB<span class="opt">可选 · 竖版封面 / Hero / Logo</span></label>
            <div class="modal-input-row">
              <input id="metaSGDBKey" type="password" placeholder="SteamGridDB API Key（留空表示不修改）">
            </div>
            <p class="field-hint">
              在 <a href="https://www.steamgriddb.com/profile/preferences/api" target="_blank" rel="noopener">steamgriddb.com</a>
              生成 Key。自动匹配只在名称足够接近时才选图；匹配不到时在游戏上右键「SteamGridDB 搜索封面」手动挑。
            </p>
          </div>

          <div class="modal-section">
            <label class="modal-label">RAWG<span class="opt">可选 · 英文简介兜底</span></label>
            <div class="modal-input-row">
              <input id="metaRAWGKey" type="password" placeholder="RAWG API Key（留空表示不修改）">
            </div>
            <p class="field-hint">
              在 <a href="https://rawg.io/apidocs" target="_blank" rel="noopener">rawg.io/apidocs</a> 注册后可见 Key。
              提供英文简介、发售日、开发商与横版背景图；不提供竖版封面。
            </p>
          </div>

          <div class="modal-section">
            <label class="modal-label">刮削状态</label>
            <div class="meta-status" id="metaStatusBox">正在读取状态…</div>
            <div id="metaProgress" class="meta-progress hidden"></div>
            <div class="meta-actions">
              <button onclick="startScrape(false)" class="btn btn-secondary">刮削缺失项</button>
              <button onclick="startScrape(true)" class="btn btn-ghost">全部重新刮削</button>
            </div>
          </div>

          <div class="modal-section">
            <label class="modal-label">TV 大屏素材</label>
            <div id="heroProgress" class="meta-progress hidden"></div>
            <div class="meta-actions">
              <button onclick="fetchHeroes(false)" class="btn btn-secondary">补全 Hero 背景图</button>
              <button onclick="fetchHeroes(true)" class="btn btn-ghost">全部重新获取</button>
            </div>
          </div>

          <div class="modal-actions">
            <span id="metaSaveHint" class="meta-save-hint"></span>
            <button onclick="saveMetaSettings()" class="btn btn-primary">保存设置</button>
          </div>
        </div>

        <!-- 常规 -->
        <div id="tab-general" class="settings-panel hidden">
          <div class="modal-section">
            <label class="modal-label">显示</label>
            <div class="gen-grid">
              <div class="gen-field">
                <span>每行卡片数</span>
                <input id="genGridSize" type="number" min="3" max="8" step="1" value="6">
              </div>
              <div class="gen-field">
                <span>默认排序</span>
                <select id="genSortOrder">
                  <option value="updated_desc">最近更新</option>
                  <option value="title_asc">名称 A→Z</option>
                  <option value="size_desc">体积从大到小</option>
                  <option value="version_desc">版本号从高到低</option>
                </select>
              </div>
            </div>
            <label class="meta-check"><input type="checkbox" id="genShowVersion"> 卡片上显示版本号</label>
            <label class="meta-check"><input type="checkbox" id="genShowRegion"> 卡片上显示地区角标</label>
          </div>

          <div class="modal-section">
            <label class="modal-label">扫描</label>
            <div class="gen-grid">
              <div class="gen-field">
                <span>目录监测间隔（0 关闭，最小 1s）</span>
                <input id="genWatchInterval" type="text" placeholder="5s">
              </div>
              <div class="gen-field">
                <span>刮削并发数</span>
                <input id="genMetaConcurrency" type="number" min="1" max="8" step="1" value="4">
              </div>
            </div>
            <label class="meta-check"><input type="checkbox" id="genAutoScrape"> 扫描到新游戏后自动刮削元数据</label>
            <p class="field-hint" id="genWatchEnvHint"></p>
          </div>

          <div class="modal-section">
            <label class="modal-label">素材缓存</label>
            <div class="gen-grid">
              <div class="gen-field">
                <span>保留天数（0 表示永久保留）</span>
                <input id="genArtCacheDays" type="number" min="0" max="3650" step="1" value="0">
              </div>
              <div class="gen-field">
                <span>&nbsp;</span>
                <button onclick="cleanArtCache()" class="btn btn-ghost">立即清理</button>
              </div>
            </div>
            <p class="field-hint" id="genArtUsage">正在统计…</p>
          </div>

          <div class="modal-section">
            <label class="modal-label">运行环境<span class="opt">只读</span></label>
            <div class="meta-status" id="genEnvBox">正在读取…</div>
            <p class="field-hint">
              EXTERNAL_IP 必须与 PS5 能访问到的地址一致。要通过环境变量或 compose 修改，界面上不提供编辑。
            </p>
          </div>

          <div class="modal-actions">
            <span id="genSaveHint" class="meta-save-hint"></span>
            <button onclick="saveGeneralSettings()" class="btn btn-primary">保存设置</button>
          </div>
        </div>
      </div>
    </div>
  </div>

  <!-- 文件夹选择器 Modal -->
  <div id="folderPickerModal" class="modal-overlay hidden">
    <div class="modal modal-lg folder-picker">
      <div class="modal-header">
        <h4><span>浏览选择服务器目录</span></h4>
        <button onclick="closeFolderPicker()" class="modal-close">✕</button>
      </div>

      <div class="folder-quick" id="pickerQuick">
        <span>快速跳转:</span>
        <button type="button" onclick="loadPickerPath('/')">/ (根目录)</button>
        <button type="button" onclick="loadPickerPath('.')" class="green">当前目录</button>
      </div>

      <div class="folder-current" id="pickerCurrentPath">/</div>
      <div id="pickerList" class="folder-list">
        <div class="empty-state">正在加载目录...</div>
      </div>

      <div class="modal-actions" style="border-top: 1px solid var(--border-soft); padding-top: 12px;">
        <button onclick="pickerGoParent()" class="btn btn-ghost">上一级</button>
        <div style="display:flex; gap:8px;">
          <button onclick="closeFolderPicker()" class="btn btn-ghost">取消</button>
          <button onclick="pickerConfirm()" class="btn btn-primary">确认选择</button>
        </div>
      </div>
    </div>
  </div>

  <script>
    /* ============== 状态 ============== */
    let games = [];
    let progressMap = {};
    let lastRenderedJson = '';
    let currentFilter = 'PS5';
    let currentContextGameId = null;
    let targetInputIdForPicker = '';
    let pickerCurrent = '/';
    let pickerParent = '/';
    let loadTimestamp = Date.now();
    let scanInFlight = false;
    // 显示样式：'cover'（竖版封面）| 'icon'（方形图标）
    let viewMode = localStorage.getItem('ps5_view_mode') || 'cover';
    let installPollTimer = null;

    // 同步网格样式类 + 按钮高亮 + 切换器显隐
    function applyViewClasses() {
      const eff = viewMode;
      const grid = document.getElementById('grid');
      grid.classList.toggle('mode-cover', eff === 'cover');
      grid.classList.toggle('mode-icon', eff === 'icon');

      document.getElementById('view-cover').classList.toggle('active', eff === 'cover');
      document.getElementById('view-icon').classList.toggle('active', eff === 'icon');
    }

    // 全局图片加载失败处理：用对应比例的占位 SVG 替代
    document.addEventListener('error', function(e) {
      const t = e.target;
      if (t && t.tagName === 'IMG' && t.classList.contains('cover-img')) {
        const card = t.closest('.ps-card');
        const title = card ? (card.dataset.title || 'GAME') : 'GAME';
        const platform = card ? (card.dataset.platform || 'PS5') : 'PS5';
        t.onerror = null;
        t.src = getFallbackSvg(title, platform, viewMode);
      }
    }, true);

    /* ============== 显示样式切换（封面 / 图标） ============== */
    function setViewMode(mode) {
      viewMode = (mode === 'icon') ? 'icon' : 'cover';
      localStorage.setItem('ps5_view_mode', viewMode);
      applyViewClasses();
      loadTimestamp = Date.now();
      render();
    }

    /* ============== 过滤 ============== */
    function setFilter(cat) {
      currentFilter = cat;
      ['PS5', 'PS4'].forEach(k => {
        const btn = document.getElementById('filter-' + k);
        btn.classList.toggle('active', k === cat);
      });
      applyViewClasses();
      loadTimestamp = Date.now();
      render();
    }

    /* ============== 占位封面 SVG（封面 2:3 / 图标 1:1） ============== */
    function getFallbackSvg(title, platform, mode) {
      // 名称过长时截断，并按长度自适应字号，避免超出画布被裁切
      let name = String(title || 'GAME').trim();
      if (name.length > 28) name = name.slice(0, 27) + '…';
      const safe = name
        .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
      const strokeCol = '#0070d1';
      const textTag = (platform === 'PS5' ? 'PS5 GAME' : 'PS4 GAME');
      const square = (mode === 'icon');
      const W = 600;
      const H = square ? 600 : 900;
      // 依据名称长度自适应字号（可用宽度约 520px，单字符宽约 0.56 * 字号）
      const maxW = 520;
      let fs = Math.floor(maxW / Math.max(1, name.length) / 0.56);
      fs = Math.max(20, Math.min(square ? 40 : 46, fs));
      const y1 = square ? '46%' : '46%';
      const y2 = square ? '60%' : '58%';
      const svg =
        '<svg xmlns="http://www.w3.org/2000/svg" width="' + W + '" height="' + H + '" viewBox="0 0 ' + W + ' ' + H + '">' +
          '<defs>' +
            '<linearGradient id="bg" x1="0" y1="0" x2="0" y2="1">' +
              '<stop offset="0%" stop-color="#131926"/>' +
              '<stop offset="100%" stop-color="#0a0d14"/>' +
            '</linearGradient>' +
          '</defs>' +
          '<rect width="' + W + '" height="' + H + '" fill="url(#bg)"/>' +
          '<rect x="24" y="24" width="' + (W-48) + '" height="' + (H-48) + '" rx="20" fill="none" stroke="' + strokeCol + '" stroke-width="2" stroke-dasharray="8 8" opacity="0.4"/>' +
          '<text x="50%" y="' + y1 + '" dominant-baseline="middle" text-anchor="middle" fill="#ffffff" font-size="' + fs + '" font-family="-apple-system,sans-serif" font-weight="700">' + safe + '</text>' +
          '<text x="50%" y="' + y2 + '" dominant-baseline="middle" text-anchor="middle" fill="' + strokeCol + '" font-size="20" font-family="-apple-system,sans-serif" font-weight="bold" letter-spacing="4">' + textTag + '</text>' +
        '</svg>';
      return 'data:image/svg+xml;utf8,' + encodeURIComponent(svg);
    }

    /* ============== 数据加载 ============== */
    async function loadGames(search = '') {
      try {
        const res = await fetch('/api/v1/games?search=' + encodeURIComponent(search));
        const json = await res.json();
        const newGames = json.data || [];
        const currentJson = JSON.stringify(newGames);
        if (currentJson !== lastRenderedJson) {
          lastRenderedJson = currentJson;
          games = newGames;
          render();
        }
      } catch (e) {
        console.error('loadGames 失败:', e);
      }
    }

    // 协议标签：nasdrive = 主机正连着本服务（唯一能认出破解 PS5 的方式），
    // DPI/RPI = 该地址上另外跑着监听端口的安装器。
    const DEVICE_PROTO = { nasdrive: '已连接', DPI: 'DPI', RPI: 'RPI' };

    function deviceLabel(dev) {
      const proto = DEVICE_PROTO[dev.protocol] || dev.protocol || '';
      const name = dev.name ? dev.name + ' ' : '';
      return name + dev.ip + (proto ? ' · ' + proto : '');
    }

    async function scanDevices(silent) {
      const select = document.getElementById('discoveredSelect');
      const icon = document.getElementById('scanIcon');
      if (icon && !silent) icon.classList.add('is-spinning');
      try {
        // 定时刷新只问「有没有主机在连」，不触发端口扫描。
        const res = await fetch('/api/v1/devices' + (silent ? '?scan=0' : ''));
        const json = await res.json();
        const devs = json.data || [];
        select.innerHTML = '<option value="">在线设备 (' + devs.length + ')</option>';
        devs.forEach(dev => {
          const opt = document.createElement('option');
          opt.value = dev.ip;
          opt.textContent = deviceLabel(dev);
          if (dev.last_seen) opt.title = '最近活动: ' + new Date(dev.last_seen).toLocaleString();
          select.appendChild(opt);
        });
        // 只在输入框为空时自动填：用户手输的地址不该被一次扫描覆盖掉。
        const input = document.getElementById('ps5IpInput');
        if (devs.length > 0 && !input.value.trim()) {
          input.value = devs[0].ip;
        }
      } catch (e) {
        if (!silent) select.innerHTML = '<option value="">扫描失败</option>';
      } finally {
        if (icon && !silent) icon.classList.remove('is-spinning');
      }
    }

    function applySelectedHost(val) {
      if (val) document.getElementById('ps5IpInput').value = val;
    }

    async function updateProgress() {
      try {
        const res = await fetch('/api/v1/progress');
        const json = await res.json();
        progressMap = {};
        if (json.data) {
          json.data.forEach(p => { progressMap[p.game_id] = p; });
        }
        renderProgressOnly();
      } catch (e) {}
    }

    function renderProgressOnly() {
      games.forEach(g => {
        const container = document.getElementById('progress-wrap-' + g.id);
        if (!container) return;
        const p = progressMap[g.id];
        if (p) {
          const label = p.state === 'pending'
            ? (p.mode === 'queue' ? '等待主机领取' : '准备安装')
            : '进度 ' + p.done + '/' + p.total;
          container.classList.remove('hidden');
          container.innerHTML =
            '<div class="progress-bar">' +
            '  <div class="progress-fill" style="width: ' + p.percent.toFixed(0) + '%"></div>' +
            '</div>' +
            '<div class="progress-info"><span class="pct">' + label + '</span></div>';
        } else {
          container.classList.add('hidden');
        }
      });
    }

    /* ============== 右键菜单 ============== */
    function showCardContextMenu(e, gameId) {
      e.preventDefault();
      e.stopPropagation();
      currentContextGameId = gameId;
      const menu = document.getElementById('contextMenu');
      menu.style.left = e.clientX + 'px';
      menu.style.top = e.clientY + 'px';
      menu.classList.remove('hidden');
    }

    function closeContextMenu() {
      const menu = document.getElementById('contextMenu');
      if (menu) menu.classList.add('hidden');
    }

    function menuUploadCover() {
      closeContextMenu();
      const input = document.getElementById('coverFileInput');
      input.value = '';
      input.click();
    }

    async function handleCoverFileSelected(input) {
      if (!input.files || input.files.length === 0 || !currentContextGameId) return;
      const file = input.files[0];
      const formData = new FormData();
      formData.append('cover', file);
      try {
        const res = await fetch('/api/v1/games/' + currentContextGameId + '/cover', {
          method: 'POST',
          body: formData
        });
        if (res.ok) {
          loadTimestamp = Date.now();
          render();
        } else {
          alert('上传封面失败');
        }
      } catch (err) {
        alert('上传异常: ' + err);
      }
    }

    async function menuFetchOnlineCover() {
      closeContextMenu();
      if (!currentContextGameId) return;
      const game = games.find(g => g.id === currentContextGameId);
      if (!game) return;
      if (!confirm('将通过 PS Store 官方源 + 镜像源抓取 "' + (game.title || game.title_id) + '" 的封面，可能耗时 3-8 秒。\n继续？')) return;
      try {
        const r = await fetch('/api/v1/games/' + currentContextGameId + '/cover/fetch', { method: 'POST' });
        const data = await r.json().catch(() => ({}));
        if (r.ok && data.status === 'ok') {
          loadTimestamp = Date.now();
          render();
        } else {
          alert('在线抓取失败: ' + (data.error || ('HTTP ' + r.status)) + '\n请确认服务器可访问 store.playstation.com');
        }
      } catch (err) {
        alert('请求异常: ' + err);
      }
    }

    async function menuDeleteCover() {
      closeContextMenu();
      if (!currentContextGameId) return;
      try {
        const res = await fetch('/api/v1/games/' + currentContextGameId + '/cover', { method: 'DELETE' });
        if (res.ok) {
          loadTimestamp = Date.now();
          render();
        } else {
          alert('删除封面失败');
        }
      } catch (err) {
        alert('操作异常: ' + err);
      }
    }

    async function menuDeleteGame() {
      closeContextMenu();
      if (!currentContextGameId) return;
      if (!confirm('确认删除此游戏记录吗？')) return;
      try {
        const res = await fetch('/api/v1/games/' + currentContextGameId, { method: 'DELETE' });
        if (res.ok) {
          loadGames();
        } else {
          alert('删除失败');
        }
      } catch (err) {
        alert('操作异常: ' + err);
      }
    }

    /* ============== 渲染 ============== */
    function render() {
      const grid = document.getElementById('grid');
      const mode = viewMode;
      grid.classList.toggle('mode-cover', mode === 'cover');
      grid.classList.toggle('mode-icon', mode === 'icon');
      grid.innerHTML = '';

      const filtered = games.filter(g => {
        const plat = (g.platform || (g.is_ps5 ? 'PS5' : 'PS4')).toUpperCase();
        const isBase = !g.category || g.category === 'game';
        return plat === currentFilter && isBase;
      });

      if (filtered.length === 0) {
        grid.innerHTML = '<div class="empty-state" style="grid-column:1/-1; padding:80px 0;">没有可显示的游戏。点击「重新扫描」开始扫描，或到「目录设置」配置扫描目录。</div>';
        return;
      }

      filtered.forEach(g => {
        const titleID = g.title_id || 'UNKNOWN';
        const platform = (g.platform || (g.is_ps5 ? 'PS5' : 'PS4')).toUpperCase();
        const iconSrc = '/api/v1/games/' + g.id + '/icon?v=' + loadTimestamp + '&mode=' + mode;
        const version = g.version || 'v1.0.0';
        const region = g.region || '港版';
        const dlcCount = g.dlc_count || 0;

        let badgeClass = 'badge badge-ps4';
        if (platform === 'PS5') badgeClass = 'badge badge-ps5';

        // ---- 刮削到的元数据（可能为空）----
        const m = g.meta || null;
        const hasMeta = !!(m && (m.summary || m.name_cn || m.art_hero));
        const year = (m && m.release_date) ? String(m.release_date).slice(0, 4) : '';
        const developer = (m && m.developer) ? m.developer : '';
        const displayTitle = (m && m.name_cn) ? m.name_cn : (g.title || '');

        // 卡片上不再放「传送到 PS5」按钮：列表页容易误触，安装入口保留在详情弹窗。
        let actionBtn = '';

        let dlcBadge = '';
        if (dlcCount > 0) {
          // DLC 清单只从 ID 旁边的徽标进入：封面上再压一个角标既挡图又重复。
          const dlcOpen = 'event.stopPropagation(); showDLCModal(\'' + titleID + '\', \'' + (g.title || '').replace(/'/g, "\\'") + '\')';
          dlcBadge = '<button onclick="' + dlcOpen + '" class="dlc-badge" title="查看 DLC 清单">DLC (' + dlcCount + ')</button>';
        }

        const card = document.createElement('div');
        card.className = 'ps-card';
        const safeTitle = (g.title || '').replace(/"/g, '&quot;');
        const safeDisplay = displayTitle.replace(/"/g, '&quot;');
        card.dataset.title = g.title || 'GAME';
        card.dataset.platform = platform;

        // 元数据摘要行：年份 · 开发商 · 评分
        let metaLine = '';
        if (year || developer || (m && m.rating > 0)) {
          const parts = [];
          if (year) parts.push('<span class="meta-year">' + year + '</span>');
          if (developer) parts.push('<span class="meta-dev" title="' + developer.replace(/"/g, '&quot;') + '">' + developer + '</span>');
          if (m && m.rating > 0) parts.push('<span class="meta-rating">★ ' + m.rating.toFixed(1) + '</span>');
          metaLine = '<div class="card-metainfo">' + parts.join('<span class="sep">·</span>') + '</div>';
        }

        const metaBadge = hasMeta ? '<span class="meta-dot" title="已刮削元数据">✦</span>' : '';

        card.innerHTML =
          '<div class="icon-container"'+
          ' onclick="openGameDetail(' + g.id + ')" oncontextmenu="showCardContextMenu(event, ' + g.id + ')">' +
          '  <img class="cover-img" src="' + iconSrc + '" alt="' + safeTitle + '" loading="lazy">' +
          '</div>' +
          '<div class="card-body">' +
          '  <div>' +
          '    <div class="card-meta">' +
          '      <div class="card-meta-left">' +
          '        <span class="' + badgeClass + '">' + platform + '</span>' +
          '        <span class="title-id" title="' + titleID + '">' + titleID + '</span>' +
          metaBadge +
          '      </div>' +
          dlcBadge +
          '    </div>' +
          '    <h3 class="card-title" title="' + safeTitle + '" onclick="event.stopPropagation(); openGameDetail(' + g.id + ')">' + safeDisplay + '</h3>' +
          metaLine +
          '    <div class="card-info">' +
          '      <span class="size">' + (g.file_size / (1024*1024*1024)).toFixed(2) + ' GB</span>' +
          '      <span class="sep">·</span>' +
          '      <span class="region">' + region + '</span>' +
          '      <span class="sep">·</span>' +
          '      <span class="version">' + version + '</span>' +
          '    </div>' +
          '  </div>' +
          '  <div id="progress-wrap-' + g.id + '" class="card-progress hidden"></div>' +
          (actionBtn ? '  <div class="card-action">' + actionBtn + '</div>' : '') +
          '</div>';
        grid.appendChild(card);
      });
      renderProgressOnly();
    }

    /* ============== DLC Modal ============== */
    async function showDLCModal(titleId, gameTitle) {
      const modal = document.getElementById('dlcModal');
      const titleIdEl = document.getElementById('dlcModalTitleId');
      const gameTitleEl = document.getElementById('dlcModalGameTitle');
      const listEl = document.getElementById('dlcModalList');
      const summaryEl = document.getElementById('dlcModalSummary');

      titleIdEl.textContent = titleId;
      gameTitleEl.textContent = gameTitle || 'DLC 追加内容';
      listEl.innerHTML = '<div class="empty-state">正在查询 DLC 数据...</div>';
      modal.classList.remove('hidden');

      try {
        const res = await fetch('/api/v1/games/dlcs?title_id=' + encodeURIComponent(titleId));
        const json = await res.json();
        const dlcs = json.data || [];
        if (dlcs.length === 0) {
          listEl.innerHTML = '<div class="empty-state">该游戏暂无关联的 DLC 文件</div>';
          summaryEl.textContent = '共 0 个追加内容';
          return;
        }
        summaryEl.textContent = '共 ' + dlcs.length + ' 个追加内容';
        listEl.innerHTML = dlcs.map(d => {
          const name = d.display_name || d.title || d.content_id || '';
          const safeName = String(name).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;');
          const rawId = String(d.content_id || d.file_path || '');
          const safeRaw = rawId.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;');
          return '<div class="dlc-item">' +
          '  <div class="info">' +
          '    <div class="name" title="' + safeRaw + '">' + safeName + '</div>' +
          '    <div class="meta">' +
          '      <span>' + (d.file_size / (1024*1024)).toFixed(1) + ' MB</span>' +
          '      <span class="sep">·</span>' +
          '      <span class="region">' + (d.region || '港版') + '</span>' +
          '      <span class="sep">·</span>' +
          '      <span>' + (d.version || 'v1.00') + '</span>' +
          '    </div>' +
          '  </div>' +
          '  <span class="tag">DLC</span>' +
          '</div>';
        }).join('');
      } catch (err) {
        listEl.innerHTML = '<div class="empty-state" style="color:var(--text-red);">获取失败: ' + err.message + '</div>';
      }
    }

    function closeDLCModal() {
      document.getElementById('dlcModal').classList.add('hidden');
    }

    /* ============== 设置弹窗（存储目录 / NAS / 元数据） ============== */
    let settingsTab = 'storage';
    let nasLoaded = false;

    function openSettings(tab) {
      document.getElementById('settingsModal').classList.remove('hidden');
      switchSettingsTab(tab || 'storage');
    }

    function switchSettingsTab(tab) {
      settingsTab = tab;
      document.querySelectorAll('.settings-tab').forEach(b => {
        b.classList.toggle('is-active', b.dataset.tab === tab);
      });
      ['storage', 'nas', 'meta', 'general'].forEach(name => {
        const panel = document.getElementById('tab-' + name);
        if (panel) panel.classList.toggle('hidden', name !== tab);
      });
      if (tab === 'storage') loadStorageSettings();
      if (tab === 'nas') loadNAS();
      if (tab === 'meta') { loadMetaSettings(); pollMetaStatus(); }
      if (tab === 'general') loadGeneralSettings();
    }

    async function loadStorageSettings() {
      try {
        const res = await fetch('/api/v1/settings');
        const json = await res.json();
        document.getElementById('modalPs5Dir').value = json.ps5_dir || '';
        document.getElementById('modalPs4Dir').value = json.ps4_dir || '';
        const customContainer = document.getElementById('customDirsContainer');
        customContainer.innerHTML = '';
        if (json.custom_dirs && json.custom_dirs.length > 0) {
          json.custom_dirs.forEach(d => addCustomDirInput(d));
        }
      } catch (e) {
        alert('读取配置失败: ' + e);
      }
    }

    function addCustomDirInput(value) {
      value = value || '';
      const container = document.getElementById('customDirsContainer');
      const idx = Date.now() + Math.floor(Math.random() * 1000);
      const inputId = 'customDir_' + idx;
      const row = document.createElement('div');
      row.id = 'row_' + inputId;
      row.className = 'row';
      row.innerHTML =
        '<input type="text" id="' + inputId + '" value="' + value.replace(/"/g, '&quot;') + '" placeholder="自定义游戏路径 (如 /volume1/games)" class="custom-dir-input" style="flex:1; background:var(--bg-input-dim); border:1px solid var(--border-soft); border-radius:10px; padding:8px 12px; font-size:12px; color:var(--text); font-family:ui-monospace,monospace;">' +
        '<button type="button" onclick="openFolderPicker(\'' + inputId + '\')" class="btn btn-secondary">选择路径</button>' +
        '<button type="button" onclick="document.getElementById(\'row_' + inputId + '\').remove()" class="btn btn-danger">删除</button>';
      container.appendChild(row);
    }

    function closeSettingsModal() {
      if (metaDirty && !confirm('有未保存的元数据设置，关闭后修改将丢失。\n仍要关闭？')) return;
      if (metaPollTimer) { clearTimeout(metaPollTimer); metaPollTimer = null; }
      document.getElementById('settingsModal').classList.add('hidden');
      setMetaDirty(false);
    }

    async function saveSettingsModal() {
      const customInputs = document.querySelectorAll('.custom-dir-input');
      const customDirs = [];
      customInputs.forEach(inp => {
        const v = inp.value.trim();
        if (v) customDirs.push(v);
      });
      const data = {
        ps5_dir: document.getElementById('modalPs5Dir').value.trim(),
        ps4_dir: document.getElementById('modalPs4Dir').value.trim(),
        custom_dirs: customDirs
      };
      const res = await fetch('/api/v1/settings', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(data)
      });
      if (res.ok) {
        closeSettingsModal();
        setTimeout(loadGames, 1000);
      } else {
        alert('保存设置失败');
      }
    }

    /* ============== 常规设置 ============== */
    function fmtBytes(n) {
      if (!n) return '0 B';
      const u = ['B', 'KB', 'MB', 'GB'];
      let i = 0, v = n;
      while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
      return v.toFixed(i === 0 ? 0 : 1) + ' ' + u[i];
    }

    async function loadGeneralSettings() {
      try {
        const r = await fetch('/api/v1/settings/general');
        if (!r.ok) throw new Error('HTTP ' + r.status);
        const j = await r.json();
        document.getElementById('genGridSize').value = j.grid_size;
        document.getElementById('genSortOrder').value = j.sort_order;
        document.getElementById('genShowVersion').checked = !!j.show_version;
        document.getElementById('genShowRegion').checked = !!j.show_region;
        document.getElementById('genWatchInterval').value = j.watch_interval;
        document.getElementById('genMetaConcurrency').value = j.meta_concurrency;
        document.getElementById('genArtCacheDays').value = j.art_cache_days;
        document.getElementById('genAutoScrape').checked = !!j.auto_scrape_new;

        const env = j.env || {};
        document.getElementById('genArtUsage').textContent =
          '已缓存 ' + (env.art_files || 0) + ' 个素材，占用 ' + fmtBytes(env.art_size) +
          '；封面 ' + (env.cover_files || 0) + ' 个，占用 ' + fmtBytes(env.cover_size) + '。';
        document.getElementById('genWatchEnvHint').textContent = env.watch_interval_env
          ? '当前由环境变量 WATCH_INTERVAL=' + env.watch_interval_env + ' 控制，此处的值不生效。'
          : '';
        document.getElementById('genEnvBox').innerHTML =
          '<div>外部地址：<b>' + esc(env.external_ip || '未设置') + '</b></div>' +
          '<div>监听端口：' + esc(String(env.port || '')) + '</div>' +
          '<div>配置目录：' + esc(env.config_dir || '') + '</div>' +
          '<div>素材目录：' + esc(env.cover_dir || '') + '</div>';
      } catch (e) {
        document.getElementById('genEnvBox').textContent = '读取失败：' + e;
      }
    }

    async function saveGeneralSettings() {
      const hint = document.getElementById('genSaveHint');
      hint.textContent = '';
      const payload = {
        grid_size: parseInt(document.getElementById('genGridSize').value, 10),
        sort_order: document.getElementById('genSortOrder').value,
        show_version: document.getElementById('genShowVersion').checked,
        show_region: document.getElementById('genShowRegion').checked,
        watch_interval: document.getElementById('genWatchInterval').value.trim(),
        meta_concurrency: parseInt(document.getElementById('genMetaConcurrency').value, 10),
        art_cache_days: parseInt(document.getElementById('genArtCacheDays').value, 10),
        auto_scrape_new: document.getElementById('genAutoScrape').checked
      };
      try {
        const r = await fetch('/api/v1/settings/general', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload)
        });
        if (!r.ok) throw new Error((await r.text()).trim() || ('HTTP ' + r.status));
        hint.textContent = '已保存';
        hint.style.color = 'var(--text-green)';
        loadGames();
      } catch (e) {
        hint.textContent = '保存失败：' + e.message;
        hint.style.color = 'var(--text-red)';
      }
    }

    async function cleanArtCache() {
      const days = parseInt(document.getElementById('genArtCacheDays').value, 10) || 0;
      const msg = days > 0
        ? '清理 ' + days + ' 天以前的素材缓存？这些图片会按需重新下载。'
        : '清空全部素材缓存（截图 / Hero / Logo）？封面不受影响，图片会按需重新下载。';
      if (!confirm(msg)) return;
      try {
        const r = await fetch('/api/v1/art/cache/clean', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ days: days })
        });
        if (!r.ok) throw new Error('HTTP ' + r.status);
        const j = await r.json();
        alert('已清理 ' + j.removed + ' 个文件，释放 ' + fmtBytes(j.freed));
        loadGeneralSettings();
      } catch (e) {
        alert('清理失败：' + e.message);
      }
    }

    /* ============== NAS 设备 ============== */
    async function loadNAS() {
      const box = document.getElementById('nasList');
      if (!box) return;
      try {
        const r = await fetch('/api/v1/nas');
        if (!r.ok) throw new Error('HTTP ' + r.status);
        renderNAS(await r.json());
        nasLoaded = true;
      } catch (e) {
        box.innerHTML = '<div class="empty-state" style="color:var(--text-red);">读取失败：' + esc(String(e)) + '</div>';
      }
    }

    async function scanNAS() {
      const box = document.getElementById('nasList');
      box.innerHTML = '<div class="empty-state">正在扫描局域网…（最多 20 秒）</div>';
      try {
        const r = await fetch('/api/v1/nas/scan', { method: 'POST' });
        if (!r.ok) throw new Error('HTTP ' + r.status);
        renderNAS(await r.json());
        nasLoaded = true;
      } catch (e) {
        box.innerHTML = '<div class="empty-state" style="color:var(--text-red);">扫描失败：' + esc(String(e)) + '</div>';
      }
    }

    // 已连接的共享排前面（名称 + IP + 共享名 + 挂载点），
    // 扫描到但没挂载的设备放后面，两者都不重复显示。
    function renderNAS(data) {
      const box = document.getElementById('nasList');
      const mounted = (data && data.mounted) || [];
      const devices = (data && data.devices) || [];
      const mountedIPs = new Set(mounted.map(m => m.ip));
      const others = devices.filter(d => !mountedIPs.has(d.ip));
      // 挂载表里多半只写了 IP，设备名要从 devices（NetBIOS 查到的）里借。
      const nameByIP = new Map(devices.map(d => [d.ip, d.name]));

      let html = '';
      if (mounted.length) {
        html += '<div class="nas-section-title">已连接</div>';
        html += mounted.map(m => {
          const host = (m.server && m.server !== m.ip) ? m.server : (nameByIP.get(m.ip) || '');
          const name = host || 'NAS';
          return '<div class="nas-item">' +
            '<div class="nas-main">' +
            '  <div class="nas-name">' + esc(name) + '<span class="nas-badge is-on">已连接</span></div>' +
            '  <div class="nas-addr">' + esc(m.ip) + ' · ' + esc(m.export) + ' · ' + esc((m.fstype || '').toUpperCase()) + '</div>' +
            '  <div class="nas-path">' + esc(m.mount_point) + '</div>' +
            '</div>' +
            '<button class="btn btn-secondary" data-path="' + esc(m.mount_point) + '" onclick="useNASPath(this.dataset.path)">用作 PS5 目录</button>' +
            '</div>';
        }).join('');
      }
      if (others.length) {
        html += '<div class="nas-section-title">局域网内发现</div>';
        html += others.map(d => {
          const services = (d.services || []).map(s => String(s).toUpperCase()).join(' / ');
          return '<div class="nas-item">' +
            '<div class="nas-main">' +
            '  <div class="nas-name">' + esc(d.name || '未命名设备') + '<span class="nas-badge">未连接</span></div>' +
            '  <div class="nas-addr">' + esc(d.ip) + (services ? ' · ' + esc(services) : '') + '</div>' +
            '</div>' +
            '</div>';
        }).join('');
      }
      if (!html) {
        html = '<div class="empty-state">还没有发现 NAS。确认游戏目录已挂载，或点「扫描局域网」。</div>';
      }
      box.innerHTML = html;
    }

    function useNASPath(path) {
      if (!path) return;
      document.getElementById('modalPs5Dir').value = path;
      switchSettingsTab('storage');
    }

    /* ============== SteamGridDB 手动选图 ============== */
    let sgdbGameId = null;

    function menuSGDB() {
      const id = currentContextGameId;
      closeContextMenu();
      if (id) openSGDB(id);
    }

    function openSGDB(gameId) {
      sgdbGameId = gameId;
      const g = games.find(x => x.id === gameId);
      document.getElementById('sgdbQuery').value = (g && (g.title || (g.meta && g.meta.name_cn))) || '';
      document.getElementById('sgdbGames').innerHTML = '';
      document.getElementById('sgdbGrids').innerHTML = '';
      document.getElementById('sgdbHint').textContent = '';
      document.getElementById('sgdbModal').classList.remove('hidden');
      sgdbSearch();
    }

    function closeSGDBModal() {
      document.getElementById('sgdbModal').classList.add('hidden');
      sgdbGameId = null;
    }

    async function sgdbSearch() {
      const q = document.getElementById('sgdbQuery').value.trim();
      const gamesBox = document.getElementById('sgdbGames');
      const gridsBox = document.getElementById('sgdbGrids');
      gridsBox.innerHTML = '';
      if (!q || !sgdbGameId) return;
      gamesBox.innerHTML = '<div class="empty-state">正在搜索…</div>';
      try {
        const r = await fetch('/api/v1/games/' + sgdbGameId + '/sgdb/search?q=' + encodeURIComponent(q));
        const j = await r.json().catch(() => ({}));
        if (!r.ok) {
          gamesBox.innerHTML = '<div class="empty-state" style="color:var(--text-red);">' + esc(j.message || ('HTTP ' + r.status)) + '</div>';
          return;
        }
        const list = j.data || [];
        if (!list.length) {
          gamesBox.innerHTML = '<div class="empty-state">没有匹配到条目，换个英文名试试。</div>';
          return;
        }
        gamesBox.innerHTML = list.map(g =>
          '<button class="sgdb-game" data-id="' + g.id + '" onclick="sgdbLoadGrids(this.dataset.id)">' +
            esc(g.name) + (g.year ? '<span class="sgdb-year">' + g.year + '</span>' : '') +
          '</button>').join('');
      } catch (e) {
        gamesBox.innerHTML = '<div class="empty-state">搜索失败：' + esc(String(e)) + '</div>';
      }
    }

    async function sgdbLoadGrids(gameId) {
      const box = document.getElementById('sgdbGrids');
      box.innerHTML = '<div class="empty-state">正在读取封面…</div>';
      try {
        const r = await fetch('/api/v1/games/' + sgdbGameId + '/sgdb/grids?game_id=' + encodeURIComponent(gameId));
        const j = await r.json().catch(() => ({}));
        if (!r.ok) {
          box.innerHTML = '<div class="empty-state">' + esc(j.message || '读取失败') + '</div>';
          return;
        }
        const grids = j.data || [];
        if (!grids.length) {
          box.innerHTML = '<div class="empty-state">该条目没有竖版封面。</div>';
          return;
        }
        box.innerHTML = grids.map(g =>
          '<button class="sgdb-grid" data-url="' + esc(g.url) + '" onclick="sgdbApply(this.dataset.url)">' +
            '<img src="' + esc(g.thumb) + '" alt="" loading="lazy">' +
          '</button>').join('');
      } catch (e) {
        box.innerHTML = '<div class="empty-state">读取失败：' + esc(String(e)) + '</div>';
      }
    }

    async function sgdbApply(url) {
      const hint = document.getElementById('sgdbHint');
      hint.textContent = '正在应用…';
      try {
        const r = await fetch('/api/v1/games/' + sgdbGameId + '/sgdb/apply', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ url: url })
        });
        if (!r.ok) {
          const j = await r.json().catch(() => ({}));
          hint.textContent = '应用失败：' + (j.message || ('HTTP ' + r.status));
          return;
        }
        hint.textContent = '已应用';
        loadTimestamp = Date.now();
        render();
        setTimeout(closeSGDBModal, 400);
      } catch (e) {
        hint.textContent = '应用失败：' + e;
      }
    }

    /* ============== 文件夹选择器 ============== */
    function openFolderPicker(targetInputId) {
      targetInputIdForPicker = targetInputId;
      const initialPath = document.getElementById(targetInputId).value.trim();
      document.getElementById('folderPickerModal').classList.remove('hidden');
      refreshPickerQuick();
      loadPickerPath(initialPath);
    }

    // 快速跳转按当前配置生成：容器里挂载点各不相同（/packages、/mnt/...），
    // 写死路径只会指向不存在的目录，所以改为读 settings 里的实际目录。
    async function refreshPickerQuick() {
      const box = document.getElementById('pickerQuick');
      if (!box) return;
      box.querySelectorAll('[data-quick]').forEach(el => el.remove());
      try {
        const r = await fetch('/api/v1/settings');
        if (!r.ok) return;
        const s = await r.json();
        const items = [
          ['PS5', s.ps5_dir],
          ['PS4', s.ps4_dir]
        ].concat((s.custom_dirs || []).map(d => ['自定义', d]));
        const seen = new Set();
        for (const [label, dir] of items) {
          const p = (dir || '').trim();
          if (!p || seen.has(p)) continue;
          seen.add(p);
          const b = document.createElement('button');
          b.type = 'button';
          b.className = 'blue';
          b.dataset.quick = '1';
          b.textContent = label + '：' + p;
          b.title = p;
          b.addEventListener('click', () => loadPickerPath(p));
          box.appendChild(b);
        }
      } catch (e) {
        console.error('读取目录配置失败', e);
      }
    }

    function closeFolderPicker() {
      document.getElementById('folderPickerModal').classList.add('hidden');
    }

    async function loadPickerPath(path) {
      const listEl = document.getElementById('pickerList');
      const pathEl = document.getElementById('pickerCurrentPath');
      listEl.innerHTML = '<div class="empty-state">正在加载目录...</div>';
      try {
        const res = await fetch('/api/v1/browse?path=' + encodeURIComponent(path || ''));
        if (!res.ok) throw new Error('路径无法读取');
        const data = await res.json();
        pickerCurrent = data.current;
        pickerParent = data.parent;
        pathEl.textContent = pickerCurrent;
        listEl.innerHTML = '';
        if (!data.dirs || data.dirs.length === 0) {
          listEl.innerHTML = '<div class="empty-state">当前目录下无子文件夹</div>';
          return;
        }
        data.dirs.forEach(d => {
          const btn = document.createElement('button');
          btn.type = 'button';
          btn.className = 'folder-item';
          const safeName = d.name.replace(/&/g, '&amp;').replace(/</g, '&lt;');
          btn.innerHTML = '<span>📁</span><span class="name">' + safeName + '</span>';
          btn.onclick = () => loadPickerPath(d.path);
          listEl.appendChild(btn);
        });
      } catch (err) {
        listEl.innerHTML = '<div class="empty-state" style="color:var(--text-red);">读取失败: ' + err.message + '</div>';
      }
    }

    function pickerGoParent() {
      if (pickerParent && pickerParent !== pickerCurrent) loadPickerPath(pickerParent);
    }

    function pickerConfirm() {
      if (targetInputIdForPicker) {
        const target = document.getElementById(targetInputIdForPicker);
        if (target) target.value = pickerCurrent;
      }
      closeFolderPicker();
    }

    /* ============== 触发扫描 ============== */
    async function triggerScan() {
      if (scanInFlight) {
        alert('扫描进行中，请稍候...');
        return;
      }
      scanInFlight = true;
      try {
        await fetch('/api/v1/scan', { method: 'POST' });
        setTimeout(() => {
          loadGames();
          scanInFlight = false;
        }, 1500);
      } catch (e) {
        scanInFlight = false;
        alert('扫描请求失败: ' + e);
      }
    }

    async function installGame(id) {
      const ps5Ip = document.getElementById('ps5IpInput').value.trim();
      if (!ps5Ip) return alert('请先输入或从列表中选择有效的 PS5 IP！');

      let res;
      try {
        res = await fetch('/api/v1/install', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ game_id: id, ps5_ip: ps5Ip, port: 9090 })
        });
      } catch (e) {
        return alert('请求异常: ' + e);
      }
      if (!res.ok) {
        const msg = await res.text();
        return alert('安装失败: ' + msg);
      }
      const resData = await res.json();
      if (!resData.task_id) {
        return alert('安装任务创建失败');
      }
      // 打开进度弹窗并开始轮询
      openInstallModal(resData.task_id);
    }

    /* ============== 安装进度弹窗 ============== */
    function openInstallModal(taskId) {
      const modal = document.getElementById('installModal');
      document.getElementById('installTaskId').value = taskId;
      document.getElementById('installTitle').textContent = '正在安装…';
      document.getElementById('installList').innerHTML = '<div class="empty-state">正在下发安装任务…</div>';
      document.getElementById('installSummary').textContent = '';
      document.getElementById('installCloseBtn').disabled = true;
      modal.classList.remove('hidden');
      pollInstall(taskId);
    }

    function closeInstallModal() {
      if (installPollTimer) { clearTimeout(installPollTimer); installPollTimer = null; }
      document.getElementById('installModal').classList.add('hidden');
    }

    const STATE_LABEL = { pending: '排队中', running: '安装中', success: '成功', failed: '失败' };
    const STATE_ICON  = { pending: '○', running: '◐', success: '✓', failed: '✕' };

    async function pollInstall(taskId) {
      let task;
      try {
        const r = await fetch('/api/v1/install/status?id=' + encodeURIComponent(taskId));
        if (!r.ok) throw new Error('HTTP ' + r.status);
        task = (await r.json()).data;
      } catch (e) {
        document.getElementById('installList').innerHTML =
          '<div class="empty-state" style="color:var(--text-red);">查询任务失败: ' + e + '</div>';
        document.getElementById('installCloseBtn').disabled = false;
        return;
      }

      // 渲染每一项
      const itemsHtml = (task.items || []).map(it => {
        const st = it.state || 'pending';
        const kindLabel = it.kind === 'base' ? '本体' : 'DLC';
        const kindCls = it.kind === 'base' ? 'kind-base' : 'kind-dlc';
        const errLine = it.error ? '<div class="inst-error">' + String(it.error).replace(/&/g,'&amp;').replace(/</g,'&lt;') + '</div>' : '';
        return '<div class="inst-item state-' + st + '">' +
          '<span class="inst-state state-' + st + '">' + (STATE_ICON[st] || '○') + '</span>' +
          '<div class="inst-info">' +
          '  <div class="inst-name" title="' + String(it.title).replace(/"/g,'&quot;') + '">' + String(it.title).replace(/&/g,'&amp;').replace(/</g,'&lt;') + '</div>' +
          errLine +
          '</div>' +
          '<span class="inst-kind ' + kindCls + '">' + kindLabel + '</span>' +
          '<span class="inst-status state-' + st + '">' + (STATE_LABEL[st] || st) + '</span>' +
          '</div>';
      }).join('');
      document.getElementById('installList').innerHTML = itemsHtml || '<div class="empty-state">无安装项</div>';

      const doneTotal = (task.done || 0) + (task.failed || 0);
      const total = task.total || 0;
      const running = (task.state === 'pending' || task.state === 'running');
      // 排队模式：服务端推不进去，要等主机上的 NASdrive 来领任务。
      const waiting = task.mode === 'queue' && task.state === 'pending';

      document.getElementById('installTitle').textContent =
        waiting ? '等待 PS5 接收…'
        : running ? ('正在安装 ' + doneTotal + '/' + total + '…')
        : '安装完成';

      const summaryEl = document.getElementById('installSummary');
      const closeBtn = document.getElementById('installCloseBtn');
      if (running) {
        summaryEl.innerHTML = waiting
          ? '<span class="inst-progress">已排队，请在 PS5 上打开 NASdrive，它会自动开始安装</span>'
          : '<span class="inst-progress">进度 ' + doneTotal + ' / ' + total + '</span>';
        // 排队时允许关掉弹窗：任务在服务端等着，主机随时会领走，
        // 不该把用户锁在一个永远不动的进度条上。
        closeBtn.disabled = !waiting;
        installPollTimer = setTimeout(() => pollInstall(taskId), 1000);
      } else {
        const okAll = task.state === 'success';
        summaryEl.innerHTML = '<span class="' + (okAll ? 'inst-ok' : 'inst-fail') + '">' +
          (task.message || (okAll ? '安装成功' : '安装失败')) + '</span>';
        closeBtn.disabled = false;
        // 安装结束后刷新一次卡片列表（进度条可能已变化）
        loadGames();
      }
    }

    /* ============== 右键菜单：详情 / 刮削 ============== */
    function menuShowDetail() {
      closeContextMenu();
      if (currentContextGameId) openGameDetail(currentContextGameId);
    }

    async function menuScrapeGame() {
      closeContextMenu();
      if (!currentContextGameId) return;
      const game = games.find(g => g.id === currentContextGameId);
      const name = game ? (game.title || game.title_id) : ('#' + currentContextGameId);
      if (!confirm('将重新刮削「' + name + '」的元数据（简介 / 发售日 / 厂商 / 高清素材）。\n继续？')) return;
      await scrapeGame(currentContextGameId);
    }

    async function scrapeGame(gameId) {
      try {
        const r = await fetch('/api/v1/games/' + gameId + '/scrape', { method: 'POST' });
        const data = await r.json().catch(() => ({}));
        if (data.status === 'ok') {
          loadTimestamp = Date.now();
          await loadGames();
          const detailOpen = !document.getElementById('gameModal').classList.contains('hidden');
          if (detailOpen) openGameDetail(gameId, true);
        } else if (data.status === 'not_found') {
          alert('未找到匹配的元数据。\n可尝试：\n· 在文件名中加入 (rawg-游戏ID) 标签强制匹配\n· 在游戏目录放置 gamelist.xml 提供中文简介\n· 检查 RAWG API Key 是否已配置');
        } else {
          alert('刮削失败: ' + (data.error || ('HTTP ' + r.status)));
        }
      } catch (e) {
        alert('请求异常: ' + e);
      }
    }

    /* ============== 游戏详情模态框 ============== */
    function esc(s) {
      return String(s == null ? '' : s)
        .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
    }

    async function openGameDetail(gameId, forceReload) {
      const game = games.find(g => g.id === gameId);
      if (!game) return;

      const modal = document.getElementById('gameModal');
      const m = game.meta || {};

      // 平台与标题
      const platform = (game.platform || (game.is_ps5 ? 'PS5' : 'PS4')).toUpperCase();
      document.getElementById('detailBadges').innerHTML =
        '<span class="badge badge-' + platform.toLowerCase() + '">' + esc(platform) + '</span>' +
        '<span class="title-id">' + esc(game.title_id || '') + '</span>';

      const cn = m.name_cn || '';
      const official = game.title || '';
      document.getElementById('detailNameCN').textContent = cn || official || '未知游戏';
      const officialEl = document.getElementById('detailNameOfficial');
      officialEl.textContent = (cn && official && cn !== official) ? official : '';
      officialEl.style.display = officialEl.textContent ? '' : 'none';

      // 事实行
      const facts = [];
      if (m.release_date) facts.push('<span class="fact"><b>发售</b>' + esc(m.release_date) + '</span>');
      if (m.developer) facts.push('<span class="fact"><b>开发</b>' + esc(m.developer) + '</span>');
      if (m.publisher) facts.push('<span class="fact"><b>发行</b>' + esc(m.publisher) + '</span>');
      if (m.rating > 0) facts.push('<span class="fact"><b>评分</b>★ ' + m.rating.toFixed(1) + '</span>');
      facts.push('<span class="fact"><b>容量</b>' + (game.file_size / (1024*1024*1024)).toFixed(2) + ' GB</span>');
      if (m.rawg_id > 0) facts.push('<span class="fact"><b>RAWG</b>#' + m.rawg_id + '</span>');
      document.getElementById('detailFacts').innerHTML = facts.join('');

      // 类型标签
      if (m.genres && m.genres.length) {
        document.getElementById('detailFacts').innerHTML +=
          '<div class="detail-genres">' + m.genres.map(x => '<span class="genre-chip">' + esc(x) + '</span>').join('') + '</div>';
      }

      // 封面与 Hero
      const coverEl = document.getElementById('detailCover');
      coverEl.src = '/api/v1/games/' + gameId + '/icon?v=' + Date.now() + '&mode=cover';
      coverEl.onerror = () => { coverEl.style.visibility = 'hidden'; };

      const heroEl = document.getElementById('detailHero');
      const heroURL = m.art_hero || m.art_banner;
      if (heroURL) {
        heroEl.style.setProperty('--hero-img', 'url("/api/v1/games/' + gameId + '/art?kind=' + (m.art_hero ? 'hero' : 'banner') + '")');
        heroEl.classList.add('has-hero');
      } else {
        heroEl.classList.remove('has-hero');
        heroEl.style.removeProperty('--hero-img');
      }

      // 操作按钮
      let actions = '';
      actions += '<button onclick="installGame(' + gameId + ')" class="btn btn-primary">传送到 PS5</button>';
      actions += '<button onclick="scrapeGame(' + gameId + ')" class="btn btn-secondary">重新刮削</button>';
      document.getElementById('detailActions').innerHTML = actions;

      // 简介
      const sumEl = document.getElementById('detailSummary');
      if (m.summary) {
        sumEl.textContent = m.summary;
        sumEl.classList.remove('is-empty');
      } else {
        sumEl.textContent = '暂无简介。可点击「重新刮削」重试（免 Key 的 Bangumi 中文源已默认启用），或在游戏目录放置 gamelist.xml 提供中文简介。';
        sumEl.classList.add('is-empty');
      }

      // 画廊（官方截图 + 宣传视频）
      renderDetailGallery(gameId, m);

      modal.classList.remove('hidden');
      if (forceReload) {
        // 重新拉一次最新元数据，避免展示旧值
        try {
          const r = await fetch('/api/v1/games/' + gameId + '/metadata');
          const data = await r.json();
          if (data && data.data && game) game.meta = data.data;
        } catch (e) {}
      }
    }

    /* ============== 详情页画廊 ============== */
    let dgItems = [];
    let dgIndex = 0;
    let dgTrackBound = false;

    function renderDetailGallery(gameId, m) {
      const wrap = document.getElementById('detailMediaWrap');
      const track = document.getElementById('dgTrack');
      if (!wrap || !track) return;
      const items = [];
      (m && m.art_screenshots ? m.art_screenshots : []).forEach(function (_, i) {
        items.push({ kind: 'image', url: '/api/v1/games/' + gameId + '/art?kind=screenshot&i=' + i });
      });
      (m && m.art_videos ? m.art_videos : []).forEach(function (id) {
        if (typeof id !== 'string' || id.length !== 11) return;
        items.push({
          kind: 'video',
          url: 'https://www.youtube.com/watch?v=' + id,
          thumb: 'https://img.youtube.com/vi/' + id + '/hqdefault.jpg'
        });
      });
      if (!items.length) {
        wrap.style.display = 'none';
        dgItems = [];
        return;
      }
      wrap.style.display = '';
      dgItems = items;
      dgIndex = 0;
      // 一屏固定露出 2.2 张，所以「2 张以内」必定装得下：让它们平分整行并藏掉箭头。
      // 不靠测量决定——弹窗刚打开时宽度可能是 0，量出来的结论会自我实现。
      document.querySelector('.dg-viewport').classList.toggle('is-static', items.length <= 2);
      track.innerHTML = items.map(function (it, i) {
        const src = it.kind === 'video' ? it.thumb : it.url;
        return '<button class="dg-tile" onclick="dgOpenAt(' + i + ')" aria-label="第 ' + (i + 1) + ' 张">' +
          '<img src="' + esc(src) + '" alt="" loading="lazy" decoding="async">' +
          (it.kind === 'video' ? '<span class="dg-play">▶</span>' : '') +
          '</button>';
      }).join('');
      document.getElementById('dgDots').innerHTML = items.map(function (it, i) {
        return '<button class="dg-dot' + (i === 0 ? ' is-active' : '') + (it.kind === 'video' ? ' is-video' : '') +
          '" onclick="dgSelect(' + i + ')" aria-label="第 ' + (i + 1) + ' 张"></button>';
      }).join('');
      // 图少的游戏一屏装得下，就让缩略图平分整行，别留一块空白
      track.style.setProperty('--dg-n', String(items.length));
      track.scrollLeft = 0;
      dgSetActive(0);
      dgSyncNav();
      // 弹窗刚显示时宽度可能还是 0，下一帧再判断一次有没有溢出
      setTimeout(dgSyncNav, 0);
      if (!dgTrackBound) {
        // 滚到哪就把圆点和序号标到哪，箭头翻页后才不会和指示器打架
        track.addEventListener('scroll', function () {
          const step = dgStepSize();
          if (step) dgSetActive(Math.round(track.scrollLeft / step));
          dgSyncNav();
        }, { passive: true });
        dgTrackBound = true;
      }
    }

    // 滚到头就把那一侧箭头收起来，避免点了没反应
    function dgSyncNav() {
      const track = document.getElementById('dgTrack');
      const vp = document.querySelector('.dg-viewport');
      if (!track || !vp) return;
      const max = track.scrollWidth - track.clientWidth;
      vp.classList.toggle('at-start', track.scrollLeft <= 4);
      vp.classList.toggle('at-end', track.scrollLeft >= max - 4);
    }

    // 一张图从「左边缘」到「下一张左边缘」的距离（图宽 + 间距）。
    function dgStepSize() {
      const track = document.getElementById('dgTrack');
      if (!track || !track.children.length) return 0;
      const first = track.children[0].getBoundingClientRect();
      if (track.children.length > 1) {
        return track.children[1].getBoundingClientRect().left - first.left;
      }
      return first.width;
    }

    function dgSetActive(i) {
      if (!dgItems.length) return;
      i = Math.max(0, Math.min(dgItems.length - 1, i));
      dgIndex = i;
      const dots = document.getElementById('dgDots');
      if (dots) {
        Array.prototype.forEach.call(dots.children, function (d, k) {
          d.classList.toggle('is-active', k === i);
        });
      }
      const idx = document.getElementById('dgIdx');
      if (idx) idx.textContent = (i + 1) + ' / ' + dgItems.length;
    }

    // 只重画全屏灯箱：走廊里的缩略图是静态的，不需要跟着换
    function dgPaint() {
      const it = dgItems[dgIndex];
      if (!it) return;
      const lb = document.getElementById('dgLightbox');
      if (!lb) return;
      const img = lb.querySelector('.dg-lb-img');
      if (img) {
        img.src = it.kind === 'video' ? it.thumb : it.url;
        img.classList.toggle('is-video', it.kind === 'video');
      }
      const cap = lb.querySelector('.dg-lb-cap');
      if (cap) cap.textContent = it.kind === 'video' ? '宣传视频' : (dgIndex + 1) + ' / ' + dgItems.length;
    }

    function dgStep(dir) {
      // 灯箱开着时箭头用来换图
      const lb = document.getElementById('dgLightbox');
      if (lb && lb.classList.contains('is-open')) {
        if (dgItems.length < 2) return;
        dgIndex = (dgIndex + dir + dgItems.length) % dgItems.length;
        dgPaint();
        return;
      }
      const track = document.getElementById('dgTrack');
      if (!track) return;
      const step = dgStepSize() || track.clientWidth * 0.8;
      track.scrollBy({ left: dir * step, behavior: 'smooth' });
    }

    function dgSelect(i) {
      const track = document.getElementById('dgTrack');
      const step = dgStepSize();
      if (track && step) track.scrollTo({ left: i * step, behavior: 'smooth' });
      dgSetActive(i);
    }

    function dgOpenAt(i) {
      dgIndex = i;
      dgOpen();
    }

    function dgOpen() {
      const it = dgItems[dgIndex];
      if (!it) return;
      // 视频直接交给浏览器，不在弹窗里内嵌播放器
      if (it.kind === 'video') {
        window.open(it.url, '_blank', 'noopener');
        return;
      }
      let layer = document.getElementById('dgLightbox');
      if (!layer) {
        layer = document.createElement('div');
        layer.id = 'dgLightbox';
        layer.className = 'dg-lightbox';
        layer.innerHTML =
          '<button class="dg-lb-close" aria-label="关闭">✕</button>' +
          '<button class="dg-lb-nav dg-lb-prev" aria-label="上一张">‹</button>' +
          '<figure class="dg-lb-figure"><img class="dg-lb-img" alt=""><figcaption class="dg-lb-cap"></figcaption></figure>' +
          '<button class="dg-lb-nav dg-lb-next" aria-label="下一张">›</button>';
        document.body.appendChild(layer);
        layer.addEventListener('click', function (e) {
          if (e.target === layer || e.target.classList.contains('dg-lb-close')) closeDgLightbox();
          else if (e.target.classList.contains('dg-lb-prev')) dgStep(-1);
          else if (e.target.classList.contains('dg-lb-next')) dgStep(1);
        });
      }
      layer.classList.add('is-open');
      dgPaint();
    }

    function closeDgLightbox() {
      const layer = document.getElementById('dgLightbox');
      if (layer) layer.classList.remove('is-open');
    }

    document.addEventListener('keydown', function (e) {
      const lb = document.getElementById('dgLightbox');
      if (!lb || !lb.classList.contains('is-open')) return;
      if (e.key === 'Escape') closeDgLightbox();
      else if (e.key === 'ArrowLeft') dgStep(-1);
      else if (e.key === 'ArrowRight') dgStep(1);
    });

    function closeGameModal() {
      document.getElementById('gameModal').classList.add('hidden');
    }

    /* ============== 元数据刮削模态框 ============== */
    let metaPollTimer = null;
    // 是否有未保存的修改：关闭时提醒，避免「填了 Key 直接点关闭」导致设置没生效
    let metaDirty = false;
    let metaBound = false;

    function setMetaDirty(dirty) {
      metaDirty = dirty;
      const hint = document.getElementById('metaSaveHint');
      if (!hint) return;
      hint.textContent = dirty ? '有未保存的修改' : '';
      hint.classList.toggle('is-dirty', dirty);
    }

    // 元数据设置是设置弹窗里的一个标签页，不再单独开窗。
    function bindMetaDirty() {
      if (metaBound) return;
      const box = document.getElementById('tab-meta');
      if (!box) return;
      // input 覆盖文本框、change 覆盖复选框；下面的程序化赋值不触发事件，所以不会误标脏
      box.addEventListener('input', () => setMetaDirty(true));
      box.addEventListener('change', () => setMetaDirty(true));
      metaBound = true;
    }

    async function loadMetaSettings() {
      bindMetaDirty();
      try {
        const r = await fetch('/api/v1/metadata/settings');
        const s = await r.json();
        document.getElementById('metaEnabled').checked = !!s.enabled;
        document.getElementById('metaBangumi').checked = s.bangumi_enabled !== false;
        document.getElementById('metaSteam').checked = s.steam_enabled !== false;
        document.getElementById('metaRAWGKey').value = '';
        document.getElementById('metaRAWGKey').placeholder =
          s.rawg_configured ? ('已配置（' + (s.rawg_key_mask || '****') + '），留空表示不修改') : 'RAWG API Key';
        document.getElementById('metaSGDBKey').value = '';
        document.getElementById('metaSGDBKey').placeholder =
          s.sgdb_configured ? ('已配置（' + (s.sgdb_key_mask || '****') + '），留空表示不修改') : 'SteamGridDB API Key';
      } catch (e) {
        console.error('读取元数据设置失败', e);
      }
    }

    async function saveMetaSettings() {
      const payload = {
        enabled: document.getElementById('metaEnabled').checked,
        bangumi_enabled: document.getElementById('metaBangumi').checked,
        steam_enabled: document.getElementById('metaSteam').checked,
        rawg_api_key: document.getElementById('metaRAWGKey').value.trim(),
        sgdb_api_key: document.getElementById('metaSGDBKey').value.trim()
      };
      try {
        const r = await fetch('/api/v1/metadata/settings', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload)
        });
        if (!r.ok) return alert('保存失败: HTTP ' + r.status);
        setMetaDirty(false);
        await loadMetaSettings();
        await pollMetaStatus();
        alert('已保存，设置立即生效。');
      } catch (e) {
        alert('请求异常: ' + e);
      }
    }

    async function startScrape(force) {
      if (force && !confirm('将重新刮削全部游戏的元数据，可能耗时较久。\n继续？')) return;
      try {
        const r = await fetch('/api/v1/metadata/scrape', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ platforms: [], force: force })
        });
        const data = await r.json().catch(() => ({}));
        if (data.status === 'already_running') {
          alert('已有刮削任务在运行中。');
        }
        await pollMetaStatus();
      } catch (e) {
        alert('请求异常: ' + e);
      }
    }

    /* ============== 批量补 Hero 背景图（SteamGridDB） ============== */
    let heroTimer = null;

    async function fetchHeroes(force) {
      if (force && !confirm('将重新获取全部游戏的 Hero 背景图，耗时较久。\n继续？')) return;
      try {
        const r = await fetch('/api/tv/artwork/heroes', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ force: !!force })
        });
        const data = await r.json().catch(() => ({}));
        if (!r.ok) {
          alert(data.message || (data.error === 'sgdb_not_configured' ? '请先填写 SteamGridDB API Key' : '启动失败'));
          return;
        }
        pollHeroes();
      } catch (e) {
        alert('请求异常: ' + e);
      }
    }

    async function pollHeroes() {
      if (heroTimer) return;
      const box = document.getElementById('heroProgress');
      const tick = async () => {
        try {
          const r = await fetch('/api/tv/artwork/status');
          const s = await r.json();
          if (!box) return;
          if (!s.running && !s.total) {
            box.classList.add('hidden');
            clearInterval(heroTimer); heroTimer = null;
            return;
          }
          box.classList.remove('hidden');
          const pct = s.total ? Math.round((s.done / s.total) * 100) : 0;
          box.innerHTML =
            '<div class="progress-bar"><div class="progress-fill" style="width:' + pct + '%"></div></div>' +
            '<div class="progress-info"><span class="pct">' + pct + '% (' + s.done + '/' + s.total + ')</span>' +
            '<span>新增 ' + s.matched + ' · 跳过 ' + s.skipped + ' · 失败 ' + s.failed + '</span></div>' +
            '<div class="meta-current">' + (s.current || '') + '</div>';
          if (!s.running) {
            clearInterval(heroTimer); heroTimer = null;
            if (s.matched > 0 && typeof loadGames === 'function') loadGames();
          }
        } catch (e) {
          clearInterval(heroTimer); heroTimer = null;
        }
      };
      await tick();
      heroTimer = setInterval(tick, 1500);
    }

    // 只留「刮到了多少」这一行：数据源开关就在上面，再列一遍清单只是重复。
    function renderMetaStatus(data) {
      const box = document.getElementById('metaStatusBox');
      const st = data.stats || {};
      box.innerHTML =
        '<div class="meta-stats">' +
        '  <span>共 ' + (st.total || 0) + ' 个本体</span>' +
        '  <span>已刮削 ' + (st.scraped || 0) + '</span>' +
        '  <span>有简介 ' + (st.with_summary || 0) + '</span>' +
        '  <span>有素材 ' + (st.with_artwork || 0) + '</span>' +
        '</div>';

      const progEl = document.getElementById('metaProgress');
      const prog = data.progress;
      if (prog && prog.running) {
        progEl.classList.remove('hidden');
        const pct = prog.total > 0 ? Math.round((prog.done + prog.failed) / prog.total * 100) : 0;
        progEl.innerHTML =
          '<div class="progress-bar"><div class="progress-fill" style="width:' + pct + '%"></div></div>' +
          '<div class="progress-info"><span class="pct">' + pct + '% (' + (prog.done + prog.failed) + '/' + prog.total + ')</span>' +
          '<span>命中 ' + prog.matched + ' · 失败 ' + prog.failed + '</span></div>' +
          '<div class="meta-current">' + esc(prog.current || '') + '</div>';
      } else {
        progEl.classList.add('hidden');
      }
      return !!(prog && prog.running);
    }

    async function pollMetaStatus() {
      if (metaPollTimer) { clearTimeout(metaPollTimer); metaPollTimer = null; }
      let running = false;
      try {
        const r = await fetch('/api/v1/metadata/status');
        const data = await r.json();
        running = renderMetaStatus(data);
        if (!running) await loadGames();
      } catch (e) {
        console.error('读取刮削状态失败', e);
      }
      if (running) {
        metaPollTimer = setTimeout(pollMetaStatus, 1500);
      }
    }

    /* ============== 启动 ============== */
    document.getElementById('searchInput').addEventListener('input', (e) => loadGames(e.target.value));
    const qs = new URLSearchParams(location.search);
    // 平台过滤：?platform=PS5|PS4
    const urlPlat = (qs.get('platform') || '').toUpperCase();
    if (['PS5', 'PS4'].includes(urlPlat)) currentFilter = urlPlat;
    // 显示样式：?view=icon|cover 优先，其次 localStorage
    const urlView = qs.get('view');
    if (urlView === 'icon' || urlView === 'cover') viewMode = urlView;
    setFilter(currentFilter);
    setViewMode(viewMode);
    loadGames();
    scanDevices();
    // 主机开着 NASdrive 时会不断发请求，轮询这个接口几乎零成本；
    // 关掉后条目 5 分钟过期，列表自然变回 0。
    setInterval(() => scanDevices(true), 30000);
    setInterval(updateProgress, 1000);
    setInterval(() => {
      const searchVal = document.getElementById('searchInput').value;
      if (!searchVal && !scanInFlight) loadGames('');
    }, 5000);

    // 深链：?game=<id> 直接打开详情；?meta=1 打开刮削面板；?q=<关键字> 预填搜索
    const urlQuery = qs.get('q');
    if (urlQuery) {
      document.getElementById('searchInput').value = urlQuery;
      loadGames(urlQuery);
    }
    const urlGame = parseInt(qs.get('game') || '', 10);
    if (urlGame > 0) {
      const tryOpen = (tries) => {
        if (games.some(g => g.id === urlGame) || tries <= 0) { openGameDetail(urlGame); return; }
        setTimeout(() => tryOpen(tries - 1), 300);
      };
      setTimeout(() => tryOpen(10), 500);
    }
    if (qs.get('meta') === '1') {
      setTimeout(() => openSettings('meta'), 700);
    }
  </script>
</body>
</html>`

// indexHTMLBytes 在包初始化时把常量转成 []byte，省掉每次请求的一次大字符串拷贝。
var indexHTMLBytes = []byte(indexHTML)
