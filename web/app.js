(function () {
  let isDraggingSeek = false;
  let isDraggingVolume = false;
  let lastImageKey = "";

  function formatSeconds(sec) {
    if (sec === undefined || sec === null || isNaN(sec) || sec < 0) {
      return "0:00";
    }
    const total = Math.floor(sec);
    const hrs = Math.floor(total / 3600);
    const mins = Math.floor((total % 3600) / 60);
    const secs = total % 60;
    const padSec = secs < 10 ? "0" + secs : "" + secs;
    if (hrs > 0) {
      const padMin = mins < 10 ? "0" + mins : "" + mins;
      return hrs + ":" + padMin + ":" + padSec;
    }
    return mins + ":" + padSec;
  }

  function syncAmbientBackground() {
    const marker = document.getElementById("np-data");
    const ambient = document.getElementById("ambient-bg");
    if (!ambient) return;
    const imgKey = marker ? marker.dataset.imageKey || "" : "";
    if (imgKey !== lastImageKey) {
      lastImageKey = imgKey;
      if (imgKey) {
        ambient.style.backgroundImage = `url('/api/image?key=${encodeURIComponent(imgKey)}&scale=fit&width=300&height=300')`;
      } else {
        ambient.style.backgroundImage = "none";
      }
    }
  }

  // Elements that already have listeners. A marker attribute would not work:
  // htmx copies attributes from old to new elements with the same id.
  const boundSliders = new WeakSet();

  function bindSliders() {
    const seekSlider = document.getElementById("seek-slider");
    const seekCurrent = document.getElementById("seek-current");
    if (seekSlider && !boundSliders.has(seekSlider)) {
      boundSliders.add(seekSlider);
      seekSlider.addEventListener("pointerdown", () => {
        isDraggingSeek = true;
      });
      seekSlider.addEventListener("input", () => {
        isDraggingSeek = true;
        if (seekCurrent) {
          seekCurrent.textContent = formatSeconds(parseFloat(seekSlider.value));
        }
      });
      seekSlider.addEventListener("change", () => {
        const zoneId = seekSlider.dataset.zoneId;
        const pos = parseFloat(seekSlider.value);
        isDraggingSeek = false;
        if (zoneId && !isNaN(pos)) {
          fetch("/api/seek", {
            method: "POST",
            headers: { "Content-Type": "application/x-www-form-urlencoded" },
            body: new URLSearchParams({
              zone_id: zoneId,
              how: "absolute",
              seconds: String(pos),
            }),
          });
        }
      });
    }

    document.querySelectorAll(".vol-slider").forEach((slider) => {
      if (boundSliders.has(slider)) return;
      boundSliders.add(slider);
      slider.addEventListener("pointerdown", () => {
        isDraggingVolume = true;
      });
      slider.addEventListener("input", () => {
        isDraggingVolume = true;
        const labelId = slider.dataset.labelId;
        const unit = slider.dataset.unit || "";
        const labelEl = labelId ? document.getElementById(labelId) : null;
        if (labelEl) {
          labelEl.textContent = slider.value + (unit ? " " + unit : "");
        }
      });
      slider.addEventListener("change", () => {
        const outputId = slider.dataset.outputId;
        const val = parseFloat(slider.value);
        isDraggingVolume = false;
        if (outputId && !isNaN(val)) {
          fetch("/api/volume", {
            method: "POST",
            headers: { "Content-Type": "application/x-www-form-urlencoded" },
            body: new URLSearchParams({
              output_id: outputId,
              how: "absolute",
              value: String(val),
            }),
          });
        }
      });
    });
  }

  // Smooth 1s local seek progression while playing
  setInterval(() => {
    if (isDraggingSeek) return;
    const marker = document.getElementById("np-data");
    const seekSlider = document.getElementById("seek-slider");
    const seekCurrent = document.getElementById("seek-current");
    if (!marker || !seekSlider) return;
    if (marker.dataset.state !== "playing") return;

    const max = parseFloat(seekSlider.max || "0");
    let cur = parseFloat(seekSlider.value || "0");
    if (max > 0 && cur < max) {
      cur = Math.min(max, cur + 1);
      seekSlider.value = String(cur);
      if (seekCurrent) {
        seekCurrent.textContent = formatSeconds(cur);
      }
    }
  }, 1000);

  // Re-bind sliders after HTMX swaps
  document.addEventListener("htmx:afterSwap", () => {
    bindSliders();
    syncAmbientBackground();
  });

  document.addEventListener("DOMContentLoaded", () => {
    bindSliders();
    syncAmbientBackground();

    function refreshPlayerUI() {
      if (isDraggingSeek || isDraggingVolume) return;
      if (window.htmx) {
        window.htmx.ajax("GET", "/ui/player", {
          target: "#player-container",
          swap: "innerHTML",
        });
      }
    }

    // Connect SSE for live updates from Roon Core
    const es = new EventSource("/api/events");
    es.addEventListener("player-update", () => {
      refreshPlayerUI();
      const browseEl = document.getElementById("browse-results");
      if (browseEl && browseEl.querySelector(".notice-banner") && window.htmx) {
        window.htmx.ajax("POST", "/api/browse/home", {
          target: "#browse-results",
          swap: "innerHTML",
        });
      }
    });

    // Periodic fallback refresh if not yet paired or no active zone shown
    setInterval(() => {
      if (!document.getElementById("np-data")) {
        refreshPlayerUI();
      }
    }, 2000);

    es.addEventListener("seek-update", (e) => {
      if (isDraggingSeek) return;
      try {
        const data = JSON.parse(e.data);
        const seekSlider = document.getElementById("seek-slider");
        const seekCurrent = document.getElementById("seek-current");
        if (seekSlider && seekSlider.dataset.zoneId === data.zone_id) {
          seekSlider.value = String(data.seek_position);
          if (seekCurrent) {
            seekCurrent.textContent = formatSeconds(data.seek_position);
          }
        }
      } catch (_) {}
    });

    // Keyboard shortcuts (Space: play/pause)
    document.addEventListener("keydown", (ev) => {
      if (
        ev.target &&
        (ev.target.tagName === "INPUT" ||
          ev.target.tagName === "TEXTAREA" ||
          ev.target.isContentEditable)
      ) {
        return;
      }
      if (ev.code === "Space") {
        const playBtn = document.getElementById("btn-playpause");
        if (playBtn && !playBtn.disabled) {
          ev.preventDefault();
          playBtn.click();
        }
      }
    });
  });
})();
