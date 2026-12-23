import android.accessibilityservice.AccessibilityServiceInfo;
import android.app.UiAutomation;
import android.graphics.Bitmap;
import android.graphics.Rect;
import android.os.HandlerThread;
import android.os.Looper;
import android.os.SystemClock;
import android.view.InputDevice;
import android.view.KeyCharacterMap;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.lang.reflect.Constructor;
import java.lang.reflect.Method;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;

/**
 * Persistent Android UiAutomation bridge for Mote.
 *
 * Started via app_process; binds 127.0.0.1:<port> and serves:
 *   GET /health -> {"ok":true}
 *   GET /dump   -> JSON array of accessibility nodes
 *
 * /dump reads the current tree synchronously WITHOUT waitForIdle().
 */
public final class MoteDriver {
    private static final int MAX_NODES = 4000;
    private static final int MAX_DEPTH = 100;

    private static UiAutomation automation;
    private static final Object dumpLock = new Object();
    private static final Object touchLock = new Object();
    private static long activeTouchDownTime = 0L;
    private static KeyCharacterMap cachedKeyMap = null;
    private static Method clearCacheMethod = null;
    private static boolean clearCacheLookedUp = false;

    public static void main(String[] args) throws Exception {
        int port = args.length > 0 ? Integer.parseInt(args[0]) : 28080;

        Looper.prepareMainLooper();
        HandlerThread handlerThread = new HandlerThread("MoteDriver");
        handlerThread.start();
        automation = connectAutomation(handlerThread.getLooper());
        configureAutomation(automation);

        Runtime.getRuntime().addShutdownHook(new Thread(() -> disconnectAutomation(automation)));

        try (ServerSocket server = new ServerSocket(port, 16, InetAddress.getByName("127.0.0.1"))) {
            System.out.println("READY " + server.getLocalPort());
            System.out.flush();
            while (true) {
                Socket socket = null;
                try {
                    socket = server.accept();
                    socket.setSoTimeout(3000);
                    handle(socket);
                } catch (Throwable ignored) {
                    // Keep serving; never log request data.
                } finally {
                    if (socket != null) {
                        try {
                            socket.close();
                        } catch (IOException ignored) {
                        }
                    }
                }
            }
        }
    }

    private static UiAutomation connectAutomation(Looper looper) throws Exception {
        Class<?> connectionClass = Class.forName("android.app.UiAutomationConnection");
        Constructor<?> connectionCtor = connectionClass.getDeclaredConstructor();
        connectionCtor.setAccessible(true);
        Object connection = connectionCtor.newInstance();

        Class<?> connectionInterface = Class.forName("android.app.IUiAutomationConnection");
        Constructor<UiAutomation> ctor =
                UiAutomation.class.getDeclaredConstructor(Looper.class, connectionInterface);
        ctor.setAccessible(true);
        UiAutomation uiAutomation = ctor.newInstance(looper, connection);

        Method connect = UiAutomation.class.getDeclaredMethod("connect");
        connect.setAccessible(true);
        connect.invoke(uiAutomation);
        return uiAutomation;
    }

    private static void configureAutomation(UiAutomation uiAutomation) {
        try {
            AccessibilityServiceInfo info = uiAutomation.getServiceInfo();
            if (info != null) {
                info.flags |= AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
                        | AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS
                        | AccessibilityServiceInfo.FLAG_INCLUDE_NOT_IMPORTANT_VIEWS;
                uiAutomation.setServiceInfo(info);
            }
        } catch (Throwable ignored) {
        }
    }

    private static void disconnectAutomation(UiAutomation uiAutomation) {
        if (uiAutomation == null) return;
        try {
            Method disconnect = UiAutomation.class.getDeclaredMethod("disconnect");
            disconnect.setAccessible(true);
            disconnect.invoke(uiAutomation);
        } catch (Throwable ignored) {
        }
    }

    private static String readLine(InputStream in) throws IOException {
        ByteArrayOutputStream buffer = new ByteArrayOutputStream();
        int b;
        boolean sawAny = false;
        while ((b = in.read()) != -1) {
            sawAny = true;
            if (b == '\n') break;
            if (b != '\r') buffer.write(b);
        }
        if (!sawAny && buffer.size() == 0) return null;
        return new String(buffer.toByteArray(), StandardCharsets.US_ASCII);
    }

    private static byte[] readBody(InputStream in, int length) throws IOException {
        if (length <= 0) return new byte[0];
        byte[] body = new byte[length];
        int offset = 0;
        while (offset < length) {
            int read = in.read(body, offset, length - offset);
            if (read == -1) break;
            offset += read;
        }
        if (offset != length) {
            byte[] partial = new byte[offset];
            System.arraycopy(body, 0, partial, 0, offset);
            return partial;
        }
        return body;
    }

    private static void handle(Socket socket) throws IOException {
        InputStream in = socket.getInputStream();
        String requestLine = readLine(in);
        if (requestLine == null) return;
        int contentLength = 0;
        String line;
        int headerCount = 0;
        while ((line = readLine(in)) != null && !line.isEmpty() && headerCount++ < 100) {
            int colon = line.indexOf(':');
            if (colon > 0 && "content-length".equalsIgnoreCase(line.substring(0, colon).trim())) {
                try {
                    contentLength = Integer.parseInt(line.substring(colon + 1).trim());
                } catch (NumberFormatException ignored) {
                    contentLength = 0;
                }
            }
        }
        OutputStream out = socket.getOutputStream();
        if (contentLength < 0 || contentLength > 4 * 1024 * 1024) {
            writeResponse(out, 413, "Payload Too Large", "{\"error\":\"payload too large\"}");
            return;
        }
        byte[] body = readBody(in, contentLength);

        String[] parts = requestLine.split(" ");
        String method = parts.length > 0 ? parts[0] : "";
        String path = parts.length > 1 ? parts[1] : "";
        int query = path.indexOf('?');
        if (query >= 0) path = path.substring(0, query);

        if ("GET".equals(method)) {
            if ("/health".equals(path)) {
                writeResponse(out, 200, "OK", "{\"ok\":true}");
                return;
            }
            if ("/dump".equals(path)) {
                String json;
                synchronized (dumpLock) {
                    json = dumpJson();
                }
                writeResponse(out, 200, "OK", json);
                return;
            }
            if ("/screenshot".equals(path)) {
                try {
                    byte[] png = captureScreenshot();
                    writeBytes(out, 200, "OK", "image/png", png);
                } catch (Throwable error) {
                    writeResponse(out, 500, "Internal Server Error", errorJson(error));
                }
                return;
            }
            if ("/tap".equals(path) || "/swipe".equals(path) || "/text".equals(path) || "/touch".equals(path) || "/clear".equals(path) || "/button".equals(path) || "/set-text".equals(path)) {
                writeResponse(out, 405, "Method Not Allowed", "{\"error\":\"method not allowed\"}");
                return;
            }
            writeResponse(out, 404, "Not Found", "{\"error\":\"not found\"}");
            return;
        }
        if ("POST".equals(method)) {
            if ("/touch".equals(path)) {
                try {
                    JSONObject json = parseJsonObject(body);
                    String phase = json.getString("phase");
                    float x = requireFiniteFloat(json, "x");
                    float y = requireFiniteFloat(json, "y");
                    injectTouch(phase, x, y);
                    writeResponse(out, 200, "OK", "{\"ok\":true}");
                } catch (Throwable error) {
                    writeResponse(out, 400, "Bad Request", errorJson(error));
                }
                return;
            }
            if ("/tap".equals(path)) {
                try {
                    JSONObject json = parseJsonObject(body);
                    float x = requireFiniteFloat(json, "x");
                    float y = requireFiniteFloat(json, "y");
                    injectTap(x, y);
                    writeResponse(out, 200, "OK", "{\"ok\":true}");
                } catch (Throwable error) {
                    writeResponse(out, 400, "Bad Request", errorJson(error));
                }
                return;
            }
            if ("/swipe".equals(path)) {
                try {
                    JSONObject json = parseJsonObject(body);
                    float x1 = requireFiniteFloat(json, "x1");
                    float y1 = requireFiniteFloat(json, "y1");
                    float x2 = requireFiniteFloat(json, "x2");
                    float y2 = requireFiniteFloat(json, "y2");
                    int durationMs = json.has("durationMs") ? json.getInt("durationMs") : 260;
                    injectSwipe(x1, y1, x2, y2, durationMs);
                    writeResponse(out, 200, "OK", "{\"ok\":true}");
                } catch (Throwable error) {
                    writeResponse(out, 400, "Bad Request", errorJson(error));
                }
                return;
            }
            if ("/text".equals(path)) {
                try {
                    JSONObject json = parseJsonObject(body);
                    String text = json.getString("text");
                    injectText(text);
                    writeResponse(out, 200, "OK", "{\"ok\":true}");
                } catch (Throwable error) {
                    writeResponse(out, 400, "Bad Request", errorJson(error));
                }
                return;
            }
            if ("/set-text".equals(path)) {
                try {
                    JSONObject json = parseJsonObject(body);
                    String text = json.optString("text", "");
                    boolean clear = json.optBoolean("clear", true);
                    boolean hasTarget = json.has("x") && json.has("y");
                    float tx = hasTarget ? requireFiniteFloat(json, "x") : -1f;
                    float ty = hasTarget ? requireFiniteFloat(json, "y") : -1f;
                    String usedMethod = setFocusedText(text, clear, hasTarget, tx, ty);
                    writeResponse(out, 200, "OK", "{\"ok\":true,\"method\":" + quote(usedMethod) + "}");
                } catch (Throwable error) {
                    writeResponse(out, 400, "Bad Request", errorJson(error));
                }
                return;
            }
            if ("/clear".equals(path)) {
                try {
                    injectClearField();
                    writeResponse(out, 200, "OK", "{\"ok\":true}");
                } catch (Throwable error) {
                    writeResponse(out, 400, "Bad Request", errorJson(error));
                }
                return;
            }
            if ("/button".equals(path)) {
                try {
                    JSONObject json = parseJsonObject(body);
                    String name = json.optString("name", "");
                    injectButton(name);
                    writeResponse(out, 200, "OK", "{\"ok\":true}");
                } catch (Throwable error) {
                    writeResponse(out, 400, "Bad Request", errorJson(error));
                }
                return;
            }
            if ("/health".equals(path) || "/dump".equals(path) || "/screenshot".equals(path)) {
                writeResponse(out, 405, "Method Not Allowed", "{\"error\":\"method not allowed\"}");
                return;
            }
            writeResponse(out, 404, "Not Found", "{\"error\":\"not found\"}");
            return;
        }
        writeResponse(out, 405, "Method Not Allowed", "{\"error\":\"method not allowed\"}");
    }

    private static JSONObject parseJsonObject(byte[] body) throws Exception {
        if (body == null || body.length == 0) return new JSONObject();
        return new JSONObject(new String(body, StandardCharsets.UTF_8));
    }

    private static float requireFiniteFloat(JSONObject json, String key) throws Exception {
        double value = json.getDouble(key);
        if (Double.isNaN(value) || Double.isInfinite(value)) {
            throw new IllegalArgumentException("invalid " + key);
        }
        return (float) value;
    }

    private static String errorJson(Throwable error) {
        String message = error != null && error.getMessage() != null ? error.getMessage() : "request failed";
        return "{\"ok\":false,\"error\":" + quote(message) + "}";
    }

    private static void clearAccessibilityCache() {
        if (automation == null) return;
        if (!clearCacheLookedUp) {
            clearCacheLookedUp = true;
            try {
                clearCacheMethod = UiAutomation.class.getMethod("clearCache");
            } catch (Throwable ignored) {
                clearCacheMethod = null;
            }
        }
        if (clearCacheMethod != null) {
            try {
                clearCacheMethod.invoke(automation);
            } catch (Throwable ignored) {
            }
        }
    }

    private static void injectTouch(String phase, float x, float y) throws IOException {
        synchronized (touchLock) {
            long now = SystemClock.uptimeMillis();
            int action;
            if ("down".equals(phase)) {
                activeTouchDownTime = now;
                action = MotionEvent.ACTION_DOWN;
            } else if ("move".equals(phase)) {
                if (activeTouchDownTime == 0L) {
                    activeTouchDownTime = now;
                    action = MotionEvent.ACTION_DOWN;
                } else {
                    action = MotionEvent.ACTION_MOVE;
                }
            } else if ("cancel".equals(phase)) {
                if (activeTouchDownTime == 0L) return;
                action = MotionEvent.ACTION_CANCEL;
            } else {
                if (activeTouchDownTime == 0L) {
                    activeTouchDownTime = now;
                }
                action = MotionEvent.ACTION_UP;
            }
            long downTime = activeTouchDownTime;
            MotionEvent event = MotionEvent.obtain(downTime, now, action, x, y, 0);
            event.setSource(InputDevice.SOURCE_TOUCHSCREEN);
            try {
                if (!automation.injectInputEvent(event, true)) {
                    throw new IOException("Failed to inject touch " + phase + " event");
                }
            } finally {
                event.recycle();
                if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
                    activeTouchDownTime = 0L;
                }
            }
        }
    }

    private static void injectTap(float x, float y) throws IOException {
        long downTime = SystemClock.uptimeMillis();
        MotionEvent down = MotionEvent.obtain(downTime, downTime, MotionEvent.ACTION_DOWN, x, y, 0);
        down.setSource(InputDevice.SOURCE_TOUCHSCREEN);
        try {
            if (!automation.injectInputEvent(down, false)) {
                throw new IOException("Failed to inject tap down event");
            }
        } finally {
            down.recycle();
        }
        try {
            Thread.sleep(25);
        } catch (InterruptedException ignored) {
            Thread.currentThread().interrupt();
        }
        long upTime = SystemClock.uptimeMillis();
        MotionEvent up = MotionEvent.obtain(downTime, upTime, MotionEvent.ACTION_UP, x, y, 0);
        up.setSource(InputDevice.SOURCE_TOUCHSCREEN);
        try {
            if (!automation.injectInputEvent(up, true)) {
                throw new IOException("Failed to inject tap up event");
            }
        } finally {
            up.recycle();
        }
    }

    private static void injectSwipe(float x1, float y1, float x2, float y2, int durationMs) throws IOException {
        int duration = Math.max(50, Math.min(5000, durationMs));
        int steps = Math.max(4, Math.min(20, duration / 16));
        long downTime = SystemClock.uptimeMillis();
        MotionEvent down = MotionEvent.obtain(downTime, downTime, MotionEvent.ACTION_DOWN, x1, y1, 0);
        down.setSource(InputDevice.SOURCE_TOUCHSCREEN);
        try {
            if (!automation.injectInputEvent(down, false)) {
                throw new IOException("Failed to inject swipe down event");
            }
        } finally {
            down.recycle();
        }
        for (int i = 1; i <= steps; i++) {
            float t = (float) i / (float) steps;
            float x = x1 + (x2 - x1) * t;
            float y = y1 + (y2 - y1) * t;
            long targetTime = downTime + (long) duration * i / steps;
            long sleepMs = targetTime - SystemClock.uptimeMillis();
            if (sleepMs > 0) {
                try {
                    Thread.sleep(sleepMs);
                } catch (InterruptedException ignored) {
                    Thread.currentThread().interrupt();
                }
            }
            boolean isUp = (i == steps);
            int action = isUp ? MotionEvent.ACTION_UP : MotionEvent.ACTION_MOVE;
            long eventTime = SystemClock.uptimeMillis();
            MotionEvent event = MotionEvent.obtain(downTime, eventTime, action, x, y, 0);
            event.setSource(InputDevice.SOURCE_TOUCHSCREEN);
            try {
                // Only sync the final UP event so intermediate moves don't pay
                // 15+ blocking input-dispatcher IPC round-trips.
                if (!automation.injectInputEvent(event, isUp)) {
                    throw new IOException("Failed to inject swipe " + (isUp ? "up" : "move") + " event");
                }
            } finally {
                event.recycle();
            }
        }
    }

    private static KeyCharacterMap getKeyCharacterMap() {
        if (cachedKeyMap == null) {
            cachedKeyMap = KeyCharacterMap.load(KeyCharacterMap.VIRTUAL_KEYBOARD);
        }
        return cachedKeyMap;
    }

    private static void injectText(String text) throws IOException {
        if (text == null || text.isEmpty()) return;
        KeyCharacterMap keyCharacterMap = getKeyCharacterMap();
        KeyEvent[] events = keyCharacterMap.getEvents(text.toCharArray());
        if (events == null || events.length == 0) {
            throw new IOException("No key events available for text");
        }
        int lastIdx = events.length - 1;
        for (int i = 0; i < events.length; i++) {
            boolean sync = (i == lastIdx);
            if (!automation.injectInputEvent(events[i], sync)) {
                throw new IOException("Failed to inject text key event");
            }
        }
    }

    private static String setFocusedText(String text, boolean clear, boolean hasTarget, float tx, float ty) throws IOException {
        // After tapping an EditText, Android may take a few frames to transfer
        // input focus away from the previously focused field. Poll briefly and,
        // when target coordinates are provided, ensure the focused node contains
        // them (with small padding) before calling ACTION_SET_TEXT.
        AccessibilityNodeInfo focused = null;
        AccessibilityNodeInfo lastEditable = null;
        Rect bounds = new Rect();
        long deadline = SystemClock.uptimeMillis() + 450L;
        while (true) {
            clearAccessibilityCache();
            try {
                focused = automation.findFocus(AccessibilityNodeInfo.FOCUS_INPUT);
            } catch (Throwable ignored) {
                focused = null;
            }
            if (focused != null && focused.isEditable()) {
                if (!hasTarget) {
                    break;
                }
                focused.getBoundsInScreen(bounds);
                int pad = 24;
                if (tx >= bounds.left - pad && tx <= bounds.right + pad && ty >= bounds.top - pad && ty <= bounds.bottom + pad) {
                    break;
                }
                if (lastEditable != null) {
                    try { lastEditable.recycle(); } catch (Throwable ignored) {}
                }
                lastEditable = focused;
                focused = null;
            } else if (focused != null) {
                try { focused.recycle(); } catch (Throwable ignored) {}
                focused = null;
            }
            if (SystemClock.uptimeMillis() >= deadline) {
                break;
            }
            try {
                Thread.sleep(15);
            } catch (InterruptedException ignored) {
                Thread.currentThread().interrupt();
                break;
            }
        }
        if (lastEditable != null) {
            try { lastEditable.recycle(); } catch (Throwable ignored) {}
        }
        if (focused != null) {
            try {
                String value = text != null ? text : "";
                if (!clear && !focused.isShowingHintText()) {
                    CharSequence existing = focused.getText();
                    if (existing != null) {
                        value = existing.toString() + value;
                    }
                }
                android.os.Bundle args = new android.os.Bundle();
                args.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, value);
                if (focused.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)) {
                    clearAccessibilityCache();
                    return "setText";
                }
            } finally {
                try {
                    focused.recycle();
                } catch (Throwable ignored) {
                }
            }
        }
        // Fallback for non-editable views / WebViews that reject ACTION_SET_TEXT.
        if (clear) {
            injectClearField();
        }
        if (text != null && !text.isEmpty()) {
            injectText(text);
        }
        return "keys";
    }

    private static void injectClearField() throws IOException {
        long now = SystemClock.uptimeMillis();
        KeyEvent[] events = new KeyEvent[] {
            new KeyEvent(now, now, KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_CTRL_LEFT, 0, KeyEvent.META_CTRL_ON | KeyEvent.META_CTRL_LEFT_ON),
            new KeyEvent(now, now, KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_A, 0, KeyEvent.META_CTRL_ON | KeyEvent.META_CTRL_LEFT_ON),
            new KeyEvent(now, now, KeyEvent.ACTION_UP, KeyEvent.KEYCODE_A, 0, KeyEvent.META_CTRL_ON | KeyEvent.META_CTRL_LEFT_ON),
            new KeyEvent(now, now, KeyEvent.ACTION_UP, KeyEvent.KEYCODE_CTRL_LEFT, 0, 0),
            new KeyEvent(now, now, KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DEL, 0, 0),
            new KeyEvent(now, now, KeyEvent.ACTION_UP, KeyEvent.KEYCODE_DEL, 0, 0),
        };
        int lastIdx = events.length - 1;
        for (int i = 0; i < events.length; i++) {
            if (!automation.injectInputEvent(events[i], i == lastIdx)) {
                throw new IOException("Failed to inject clear key event");
            }
        }
    }

    private static void injectButton(String name) throws IOException {
        int keyCode;
        if ("home".equals(name)) {
            keyCode = KeyEvent.KEYCODE_HOME;
        } else if ("back".equals(name)) {
            keyCode = KeyEvent.KEYCODE_BACK;
        } else if ("app_switcher".equals(name)) {
            keyCode = KeyEvent.KEYCODE_APP_SWITCH;
        } else if ("lock".equals(name)) {
            keyCode = KeyEvent.KEYCODE_POWER;
        } else {
            throw new IllegalArgumentException("Unsupported button: " + name);
        }
        long now = SystemClock.uptimeMillis();
        KeyEvent down = new KeyEvent(now, now, KeyEvent.ACTION_DOWN, keyCode, 0);
        KeyEvent up = new KeyEvent(now, now, KeyEvent.ACTION_UP, keyCode, 0);
        if (!automation.injectInputEvent(down, false) || !automation.injectInputEvent(up, true)) {
            throw new IOException("Failed to inject button " + name);
        }
    }

    private static byte[] captureScreenshot() throws IOException {
        Bitmap bitmap = automation.takeScreenshot();
        if (bitmap == null) {
            throw new IOException("takeScreenshot returned null");
        }
        ByteArrayOutputStream output = new ByteArrayOutputStream();
        try {
            if (!bitmap.compress(Bitmap.CompressFormat.PNG, 100, output)) {
                throw new IOException("Failed to compress screenshot PNG");
            }
        } finally {
            bitmap.recycle();
        }
        return output.toByteArray();
    }

    private static String dumpJson() {
        // Clear UiAutomation's AccessibilityCache so post-input reads never
        // return stale text/focus state when an app omits cache-invalidating events.
        clearAccessibilityCache();
        AccessibilityNodeInfo selectedRoot = null;
        AccessibilityNodeInfo highestRoot = null;
        int highestLayer = Integer.MIN_VALUE;
        List<AccessibilityWindowInfo> windows = null;
        try {
            windows = automation.getWindows();
        } catch (Throwable ignored) {
            windows = null;
        }
        if (windows != null) {
            for (AccessibilityWindowInfo window : windows) {
                if (window == null) continue;
                AccessibilityNodeInfo root = null;
                try {
                    if (window.getType() != AccessibilityWindowInfo.TYPE_APPLICATION) continue;
                    root = window.getRoot();
                    if (root == null) continue;
                    if (window.isFocused() || window.isActive()) {
                        if (selectedRoot == null) {
                            selectedRoot = root;
                            root = null;
                            if (highestRoot != null) {
                                highestRoot.recycle();
                                highestRoot = null;
                            }
                        }
                    } else if (selectedRoot == null) {
                        int layer = window.getLayer();
                        if (highestRoot == null || layer > highestLayer) {
                            if (highestRoot != null) highestRoot.recycle();
                            highestRoot = root;
                            root = null;
                            highestLayer = layer;
                        }
                    }
                } catch (Throwable ignored) {
                } finally {
                    if (root != null) {
                        try {
                            root.recycle();
                        } catch (Throwable ignored) {
                        }
                    }
                }
            }
            for (AccessibilityWindowInfo window : windows) {
                if (window != null) {
                    try {
                        window.recycle();
                    } catch (Throwable ignored) {
                    }
                }
            }
        }
        if (selectedRoot == null) {
            selectedRoot = highestRoot;
        }
        if (selectedRoot == null) {
            try {
                selectedRoot = automation.getRootInActiveWindow();
            } catch (Throwable ignored) {
                selectedRoot = null;
            }
        }
        if (selectedRoot == null) {
            return "[]";
        }

        StringBuilder json = new StringBuilder(4096);
        json.append('[');
        int[] count = {0};
        boolean[] first = {true};
        appendNode(selectedRoot, json, count, first, 0);
        json.append(']');
        return json.toString();
    }

    private static void appendNode(
            AccessibilityNodeInfo node,
            StringBuilder json,
            int[] count,
            boolean[] first,
            int depth) {
        if (node == null) return;
        try {
            if (count[0] >= MAX_NODES || depth > MAX_DEPTH) return;
            count[0]++;

            Rect bounds = new Rect();
            node.getBoundsInScreen(bounds);
            String boundsText = "[" + bounds.left + "," + bounds.top + "]["
                    + bounds.right + "," + bounds.bottom + "]";

            if (!first[0]) json.append(',');
            first[0] = false;

            json.append('{');
            json.append("\"text\":").append(quote(node.getText()));
            json.append(",\"contentDesc\":").append(quote(node.getContentDescription()));
            json.append(",\"resourceId\":").append(quote(node.getViewIdResourceName()));
            json.append(",\"className\":").append(quote(node.getClassName()));
            json.append(",\"bounds\":").append(quote(boundsText));
            json.append(",\"clickable\":").append(node.isClickable());
            json.append(",\"enabled\":").append(node.isEnabled());
            json.append(",\"focused\":").append(node.isFocused());
            json.append(",\"scrollable\":").append(node.isScrollable());
            json.append(",\"checkable\":").append(node.isCheckable());
            json.append(",\"checked\":").append(node.isChecked());
            if (node.isShowingHintText()) {
                json.append(",\"showingHint\":true");
            }
            json.append('}');

            int childCount = node.getChildCount();
            for (int i = 0; i < childCount; i++) {
                AccessibilityNodeInfo child = node.getChild(i);
                if (child != null) {
                    appendNode(child, json, count, first, depth + 1);
                }
            }
        } finally {
            try {
                node.recycle();
            } catch (Throwable ignored) {
            }
        }
    }

    private static String quote(CharSequence value) {
        if (value == null) return "\"\"";
        String text = value.toString();
        StringBuilder out = new StringBuilder(text.length() + 2);
        out.append('"');
        for (int i = 0; i < text.length(); i++) {
            char c = text.charAt(i);
            switch (c) {
                case '"':
                    out.append("\\\"");
                    break;
                case '\\':
                    out.append("\\\\");
                    break;
                case '\b':
                    out.append("\\b");
                    break;
                case '\f':
                    out.append("\\f");
                    break;
                case '\n':
                    out.append("\\n");
                    break;
                case '\r':
                    out.append("\\r");
                    break;
                case '\t':
                    out.append("\\t");
                    break;
                default:
                    if (c < 0x20) {
                        out.append(String.format("\\u%04x", (int) c));
                    } else {
                        out.append(c);
                    }
            }
        }
        out.append('"');
        return out.toString();
    }

    private static void writeResponse(
            OutputStream out, int status, String reason, String json) throws IOException {
        writeBytes(out, status, reason, "application/json", json.getBytes(StandardCharsets.UTF_8));
    }

    private static void writeBytes(
            OutputStream out, int status, String reason, String contentType, byte[] body) throws IOException {
        String headers = "HTTP/1.1 " + status + " " + reason + "\r\n"
                + "Content-Type: " + contentType + "\r\n"
                + "Content-Length: " + body.length + "\r\n"
                + "Connection: close\r\n"
                + "Cache-Control: no-store\r\n\r\n";
        out.write(headers.getBytes(StandardCharsets.US_ASCII));
        out.write(body);
        out.flush();
    }
}
