// Shows the files given in the system's Quick Look panel and ends when the
// panel is closed. It is run by osascript as JavaScript for Automation, and
// uses QLPreviewPanel, the API apps use, through the Objective-C bridge.
//
// The panel takes the focus, as Finder's does: a movie plays only in a
// panel that has it, and its keys reach it. When the panel closes, the
// focus is given back to the app that had it, the terminal tfx runs in.
// The panel does not hide when another app is chosen, and the events are
// taken by hand, since NSApplication's run would not return when the
// panel closes.
//
// The bridge gives NSInteger and NSUInteger values as strings: constants
// and properties of those types are made numbers before any arithmetic.
ObjC.import('AppKit');
ObjC.import('Quartz');

// Keys, by the virtual key codes of the keyboard, that Finder's Quick Look
// answers and the panel alone does not.
const keySpace = 49;
const keyEscape = 53;
const keyLeft = 123;
const keyRight = 124;
const keyDown = 125;
const keyUp = 126;

function run(argv) {
  if (argv.length === 0) {
    throw new Error('no files to show');
  }
  const app = $.NSApplication.sharedApplication;
  app.setActivationPolicy($.NSApplicationActivationPolicyAccessory);
  app.finishLaunching;

  ObjC.registerSubclass({
    name: 'TfxQuickLookItems',
    superclass: 'NSObject',
    protocols: ['QLPreviewPanelDataSource'],
    methods: {
      'numberOfPreviewItemsInPreviewPanel:': {
        types: ['long', ['id']],
        implementation: function () { return argv.length; },
      },
      'previewPanel:previewItemAtIndex:': {
        types: ['id', ['id', 'long']],
        implementation: function (_, i) { return $.NSURL.fileURLWithPath(argv[i]); },
      },
    },
  });
  const items = $.TfxQuickLookItems.alloc.init;

  const panel = $.QLPreviewPanel.sharedPreviewPanel;
  panel.hidesOnDeactivate = false;
  panel.dataSource = items;
  const before = $.NSWorkspace.sharedWorkspace.frontmostApplication;
  app.activateIgnoringOtherApps(true);
  panel.makeKeyAndOrderFront(null);
  panel.reloadData;

  // Every kind of event: NSEventMaskAny comes from the bridge as a string.
  const anyEvent = Number.MAX_SAFE_INTEGER;
  const keyDownType = Number($.NSEventTypeKeyDown);
  // The panel is waited for to show, for a while at most, then to close.
  const showBy = Date.now() + 10000;
  let shown = false;
  for (;;) {
    const e = app.nextEventMatchingMaskUntilDateInModeDequeue(
      anyEvent, $.NSDate.dateWithTimeIntervalSinceNow(0.2), $.NSDefaultRunLoopMode, true);
    if (!e.isNil() && !(Number(e.type) === keyDownType && pressed(panel, Number(e.keyCode), argv.length))) {
      app.sendEvent(e);
    }
    if (panel.isVisible) {
      shown = true;
    } else if (shown) {
      giveBack(app, before);
      return;
    } else if (Date.now() > showBy) {
      throw new Error('the Quick Look panel did not show');
    }
  }
}

// pressed answers a key pressed in the panel, as Finder's Quick Look does,
// and reports whether it did: space and escape close the panel, and the
// arrows go to the file before or after, round the n files.
function pressed(panel, key, n) {
  const at = Number(panel.currentPreviewItemIndex);
  switch (key) {
    case keySpace:
    case keyEscape:
      panel.orderOut(null);
      return true;
    case keyLeft:
    case keyUp:
      panel.currentPreviewItemIndex = (at + n - 1) % n;
      return true;
    case keyRight:
    case keyDown:
      panel.currentPreviewItemIndex = (at + 1) % n;
      return true;
  }
  return false;
}

// giveBack gives the focus back to the app that had it before the panel,
// if any is left. On macOS 14 and later an app is activated only when the
// active one yields to it.
function giveBack(app, before) {
  if (before.isNil() || before.terminated) {
    return;
  }
  if (app.respondsToSelector('yieldActivationToApplication:')) {
    app.yieldActivationToApplication(before);
  }
  before.activateWithOptions(0);
}
