// Runs before the page is drawn, so a chosen light or dark look never flashes the other one.
const theme = localStorage.getItem('glassroom.theme');
if (theme === 'light' || theme === 'dark') document.documentElement.dataset.theme = theme;
