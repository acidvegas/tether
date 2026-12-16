// tether - Developed by acidvegas (https://github.com/acidvegas)
// docs/landing.js: the landing page's motion and small interactions

'use strict';

const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];
const calm = matchMedia('(prefers-reduced-motion: reduce)').matches;
document.documentElement.classList.add('js');

// the nav gets a glass background once the page scrolls
const nav = document.querySelector('.nav');
const navState = () => nav.classList.toggle('solid', scrollY > 20);
addEventListener('scroll', navState, { passive: true });
navState();

// copy the install commands without the prompts
const copy = document.querySelector('.copy');
copy.addEventListener('click', async () => {
	await navigator.clipboard.writeText(document.querySelector('.term code').textContent.replace(/^\$ /gm, ''));
	copy.textContent = 'Copied';
	setTimeout(() => copy.textContent = 'Copy', 1600);
});

// the desk window flips between its views on its own until someone picks one
const modes = $$('.modes button');
const deskImgs = $$('.desk-window .swap img');
const mode = i => {
	modes.forEach((b, j) => b.setAttribute('aria-selected', j === i));
	deskImgs.forEach((img, j) => img.classList.toggle('on', j === i));
};
const flip = calm ? null : setInterval(() => mode((deskImgs.findIndex(img => img.classList.contains('on')) + 1) % deskImgs.length), 4000);
modes.forEach((b, i) => b.addEventListener('click', () => { clearInterval(flip); mode(i); }));

// each chapter: the panel in the middle of the screen picks what its device shows
$$('.story').forEach(story => {
	const stage = story.querySelector('.stage');
	const imgs = $$('.swap img', stage);
	const panels = $$('.panel', story);
	const show = n => imgs.forEach((img, i) => img.classList.toggle('on', i === n));
	let loop = null, first = null;

	// the steering wheel: press next, the mic opens, then it sends and goes idle again
	const press = () => {
		stage.classList.add('press');
		show(1);
		setTimeout(() => stage.classList.remove('press'), 900);
		setTimeout(() => loop && show(0), 2800);
	};
	const wheel = on => {
		stage.classList.toggle('wheel-on', on);
		clearTimeout(first);
		clearInterval(loop);
		loop = null;
		if (!on || calm) return;
		show(0);
		first = setTimeout(press, 700);
		loop = setInterval(press, 4200);
	};

	const pick = panel => {
		panels.forEach(p => p.classList.toggle('on', p === panel));
		stage.classList.toggle('alert-on', 'alert' in panel.dataset);
		stage.classList.toggle('voice-on', 'voice' in panel.dataset);
		const w = 'wheel' in panel.dataset;
		wheel(w);
		if (!w) show(+panel.dataset.screen);
	};
	const watch = new IntersectionObserver(entries => entries.forEach(e => e.isIntersecting && pick(e.target)), { rootMargin: '-45% 0px -45% 0px' });
	panels.forEach(p => watch.observe(p));
	pick(panels[0]);
});

// everything below is motion; without GSAP, or with reduced motion, the page is already complete
addEventListener('load', () => {
	if (!window.gsap || !window.ScrollTrigger || calm) return;
	gsap.registerPlugin(ScrollTrigger);

	gsap.from('.hero-copy > *', { y: 30, opacity: 0, duration: 0.9, ease: 'power3.out', stagger: 0.08 });
	gsap.from('.hero-art .phone', { y: 80, opacity: 0, duration: 1.2, ease: 'power3.out', delay: 0.2 });

	// headings rise in as they reach the viewport
	$$('.chapter-head, .themes h2, .themes .sub, .start-grid > *').forEach(el =>
		gsap.from(el, { y: 40, opacity: 0, duration: 0.9, ease: 'power3.out', scrollTrigger: { trigger: el, start: 'top 88%' } }));

	// the desk window tilts up into place as it scrolls in
	gsap.fromTo('.desk-window', { rotateX: 18, scale: 0.92, transformPerspective: 1600, opacity: 0.4 }, { rotateX: 0, scale: 1, opacity: 1, ease: 'none', scrollTrigger: { trigger: '.desk-window', start: 'top 95%', end: 'top 35%', scrub: true } });
});
