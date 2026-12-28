// With media off (view.c's media_off) WebKit makes an <audio> a plain
// element, but new Audio() still a real one, whose player ends the web
// process: here it is the plain element too, and its play() is refused as
// a media element's that cannot play its source. WebKit puts no user script
// into a frame's initial empty document, whose Audio stays WebKit's.
(function () {
  function refused() {
    return Promise.reject(new DOMException('This browser plays no media.', 'NotSupportedError'));
  }
  function nothing() {}
  function Audio(src) {
    const a = document.createElement('audio');
    a.setAttribute('preload', 'auto');
    if (src !== undefined) a.setAttribute('src', src);
    a.play = refused;
    a.pause = a.load = nothing;
    a.canPlayType = function () {
      return '';
    };
    return a;
  }
  Object.defineProperty(window, 'Audio', { value: Audio, writable: true, configurable: true });
})();
