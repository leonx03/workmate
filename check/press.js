// press presses a button of a question, once such a press counts. For half a second after the strip of messages that
// wait moved, the page takes a press for one on what stood there, and does nothing. That strip goes as soon as the agent
// has the message, so with a quick agent it can be just before its question.
exports.press = async button => {
  await button.waitFor();
  await button.page().evaluate(async () => {
    // The page hears of a new size after the layout, so this looks after that too, and not before it in the same frame.
    const frame = () => new Promise(r => requestAnimationFrame(() => { const o = new ResizeObserver(() => { o.disconnect(); r() }); o.observe(document.body) }));
    do await frame(); while (performance.now() - movedAt.strip < 500);
  });
  await button.click();
};
