// Entry point and router: "/" is the landing page, "/r/<review id>" a review.
import './styles.css';
import { renderLanding } from './landing.js';
import { renderMessage, renderReview } from './review.js';

const app = document.getElementById('app');
const path = location.pathname;
const reviewMatch = /^\/r\/([^/]+)\/?$/.exec(path);

if (reviewMatch) {
  let id = '';
  try {
    id = decodeURIComponent(reviewMatch[1]);
  } catch {
    id = '';
  }
  renderReview(app, id);
} else if (path === '/' || path === '/index.html') {
  renderLanding(app);
} else {
  renderMessage(app, 'Page not found', 'There is nothing at this address.');
}
