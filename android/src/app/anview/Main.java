package app.anview;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Vibrator;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.view.inputmethod.InputMethodManager;
import android.webkit.JavascriptInterface;
import android.webkit.ValueCallback;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.InetAddress;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.net.SocketTimeoutException;
import java.util.Enumeration;
import org.json.JSONObject;

/** Тонкая оболочка: интерфейс лежит внутри APK, наружу идёт только шифрованный канал к ПК. */
public class Main extends Activity {
    private WebView web;
    private String link;
    private boolean loaded, keyboard;
    private volatile boolean active;
    private volatile Thread finder;

    @Override protected void onCreate(Bundle b) {
        super.onCreate(b);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        if (Build.VERSION.SDK_INT >= 28) {
            try { // картинка занимает и область вокруг камеры
                WindowManager.LayoutParams lp = getWindow().getAttributes();
                WindowManager.LayoutParams.class.getField("layoutInDisplayCutoutMode").setInt(lp, 1);
                getWindow().setAttributes(lp);
            } catch (Exception ignored) { }
        }
        link = linkOf(getIntent());
        final FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(0xff131820);
        web = new WebView(this);
        web.setBackgroundColor(0xff131820);
        web.setOverScrollMode(View.OVER_SCROLL_NEVER);
        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        s.setTextZoom(100);
        web.setWebViewClient(new WebViewClient() {
            @Override public boolean shouldOverrideUrlLoading(WebView v, String url) { return true; }
            @Override public void onPageFinished(WebView v, String url) { loaded = true; }
        });
        web.addJavascriptInterface(new Bridge(), "AnApp");
        root.addView(web, new FrameLayout.LayoutParams(-1, -1));
        root.setOnApplyWindowInsetsListener(new View.OnApplyWindowInsetsListener() {
            @Override public WindowInsets onApplyWindowInsets(View v, WindowInsets in) {
                int bottom = in.getSystemWindowInsetBottom();
                boolean kb = bottom > 120 * getResources().getDisplayMetrics().density;
                root.setPadding(0, 0, 0, kb ? bottom : 0);
                if (keyboard && !kb) js("window.onKeyboardHidden&&onKeyboardHidden()");
                keyboard = kb;
                return in.consumeSystemWindowInsets();
            }
        });
        setContentView(root);
        immersive();
        web.loadDataWithBaseURL("http://anview.local/", page(), "text/html", "utf-8", "http://anview.local/");
    }

    private String page() {
        try {
            InputStream in = getAssets().open("index.html");
            ByteArrayOutputStream o = new ByteArrayOutputStream();
            byte[] b = new byte[16384];
            for (int n; (n = in.read(b)) > 0; ) o.write(b, 0, n);
            in.close();
            return o.toString("UTF-8");
        } catch (Exception e) { return "AnView: " + e; }
    }

    private void immersive() {
        getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LAYOUT_STABLE | View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN
            | View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION | View.SYSTEM_UI_FLAG_FULLSCREEN | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION
            | View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY);
    }

    private static String linkOf(Intent i) {
        Uri u = i == null ? null : i.getData();
        return u != null && "anview".equals(u.getScheme()) ? u.toString() : null;
    }

    @Override protected void onNewIntent(Intent i) {
        super.onNewIntent(i);
        String l = linkOf(i);
        if (l == null) return;
        if (loaded) js("onLink(" + JSONObject.quote(l) + ")"); else link = l;
    }

    @Override public void onWindowFocusChanged(boolean f) { super.onWindowFocusChanged(f); if (f) immersive(); }
    @Override protected void onResume() { super.onResume(); web.onResume(); active = true; startFinder(); }
    @Override protected void onPause() { active = false; finder = null; web.onPause(); super.onPause(); }
    @Override protected void onDestroy() { web.destroy(); super.onDestroy(); }

    @Override public void onBackPressed() {
        web.evaluateJavascript("window.onBack?onBack():false", new ValueCallback<String>() {
            @Override public void onReceiveValue(String v) { if (!"true".equals(v)) moveTaskToBack(true); }
        });
    }

    private void js(final String code) {
        runOnUiThread(new Runnable() { @Override public void run() { web.evaluateJavascript(code, null); } });
    }

    /** Ищет запущенный AnView в домашней сети коротким широковещательным запросом. */
    private void startFinder() {
        Thread t = new Thread(new Runnable() { @Override public void run() { find(); } }, "finder");
        finder = t;
        t.start();
    }

    private void find() {
        Thread me = Thread.currentThread();
        DatagramSocket s = null;
        try {
            s = new DatagramSocket();
            s.setBroadcast(true);
            s.setSoTimeout(700);
            byte[] q = "ANVIEW?1".getBytes("US-ASCII");
            for (int round = 0; active && finder == me; round++) {
                ask(s, q, InetAddress.getByName("255.255.255.255"));
                Enumeration<NetworkInterface> e = NetworkInterface.getNetworkInterfaces();
                while (e != null && e.hasMoreElements()) {
                    NetworkInterface n = e.nextElement();
                    if (!n.isUp() || n.isLoopback()) continue;
                    for (InterfaceAddress a : n.getInterfaceAddresses()) if (a.getBroadcast() != null) ask(s, q, a.getBroadcast());
                }
                long end = System.currentTimeMillis() + (round < 5 ? 900 : 4000);
                while (active && finder == me && System.currentTimeMillis() < end) {
                    DatagramPacket p = new DatagramPacket(new byte[512], 512);
                    try { s.receive(p); } catch (SocketTimeoutException x) { continue; }
                    try {
                        JSONObject o = new JSONObject(new String(p.getData(), 0, p.getLength(), "UTF-8"));
                        js("window.onFound&&onFound(" + JSONObject.quote(o.getString("id")) + "," + JSONObject.quote(o.getString("name")) + ","
                            + JSONObject.quote(p.getAddress().getHostAddress() + ":" + o.getInt("port")) + ")");
                    } catch (Exception ignored) { }
                }
            }
        } catch (Exception ignored) {
        } finally { if (s != null) s.close(); }
        if (active && finder == me) { // сеть пропала: попробуем позже
            try { Thread.sleep(2000); } catch (InterruptedException x) { return; }
            if (active && finder == me) startFinder();
        }
    }

    private static void ask(DatagramSocket s, byte[] q, InetAddress to) {
        try { s.send(new DatagramPacket(q, q.length, to, 47801)); } catch (Exception ignored) { }
    }

    private class Bridge {
        @JavascriptInterface public String takeLink() { String l = link; link = null; return l == null ? "" : l; }
        @JavascriptInterface public String model() { return Build.MANUFACTURER.toUpperCase().charAt(0) + Build.MANUFACTURER.substring(1) + " " + Build.MODEL; }
        @JavascriptInterface public void discover() { }
        @JavascriptInterface public void buzz(int ms) {
            Vibrator v = (Vibrator) getSystemService(Context.VIBRATOR_SERVICE);
            if (v != null) v.vibrate(Math.min(ms, 60));
        }
        @JavascriptInterface public void showKeyboard() {
            runOnUiThread(new Runnable() { @Override public void run() {
                web.requestFocus();
                ((InputMethodManager) getSystemService(INPUT_METHOD_SERVICE)).showSoftInput(web, 0);
            } });
        }
        @JavascriptInterface public void hideKeyboard() {
            runOnUiThread(new Runnable() { @Override public void run() {
                ((InputMethodManager) getSystemService(INPUT_METHOD_SERVICE)).hideSoftInputFromWindow(web.getWindowToken(), 0);
            } });
        }
    }
}
