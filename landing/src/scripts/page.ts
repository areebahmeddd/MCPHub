const announcer = document.querySelector<HTMLElement>("[data-copy-status]")!;

for (const button of document.querySelectorAll<HTMLElement>("[data-copy]")) {
  const command = button.previousElementSibling!;
  let reset: number | undefined;
  button.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(command.textContent);
      button.dataset.copied = "";
      announcer.textContent = "Copied";
    } catch {
      getSelection()?.selectAllChildren(command);
      announcer.textContent = "Could not copy. The command is selected.";
    }
    clearTimeout(reset);
    reset = window.setTimeout(() => {
      delete button.dataset.copied;
      announcer.textContent = "";
    }, 2000);
  });
}

const observer = new IntersectionObserver(
  (entries) => {
    for (const { isIntersecting, target } of entries) {
      if (!isIntersecting) continue;
      delete (target as HTMLElement).dataset.waiting;
      observer.unobserve(target);
    }
  },
  { threshold: 0.35 },
);

for (const element of document.querySelectorAll<HTMLElement>("[data-play]")) {
  element.dataset.waiting = "";
  observer.observe(element);
}
