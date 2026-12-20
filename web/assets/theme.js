// 尽早应用配色主题，避免首屏闪烁（受 CSP script-src 'self' 约束，独立文件）
(function () {
  var ok = { azure: 1, qingci: 1, muyu: 1, paper: 1 };
  var t = null;
  try { t = localStorage.getItem('im_theme'); } catch (e) {}
  document.documentElement.dataset.theme = ok[t] ? t : 'azure';
})();
