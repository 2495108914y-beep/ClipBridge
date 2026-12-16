package app.clipbridge;

import android.app.Activity;
import android.app.KeyguardManager;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.WindowManager;
import android.widget.FrameLayout;
import android.widget.Toast;

/**
 * Private notification entry point: only a user invoking the immutable PendingIntent
 * can launch it outside this package. No Intent input is inspected or relayed.
 */
public final class QuickSendActivity extends Activity {
    private final Handler ui=new Handler(Looper.getMainLooper());
    private boolean handled;
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        if(state!=null) { handled=true; finish(); return; }
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        setContentView(new FrameLayout(this));
        ui.postDelayed(()->{
            if(!handled && !isFinishing()) {
                handled=true;
                Toast.makeText(this,"无法读取剪贴板，请在剪桥前台发送",Toast.LENGTH_SHORT).show();
                finish();
            }
        },2600L);
    }
    @Override public void onWindowFocusChanged(boolean focused) {
        super.onWindowFocusChanged(focused);
        if(!focused || handled || isFinishing()) return;
        handled=true;
        KeyguardManager lock=getSystemService(KeyguardManager.class);
        SyncService sync=SyncService.instance;
        if(lock.isDeviceLocked() || lock.isKeyguardLocked())
            Toast.makeText(this,"请解锁后发送",Toast.LENGTH_SHORT).show();
        else if(sync==null || !sync.online())
            Toast.makeText(this,"请先连接电脑",Toast.LENGTH_SHORT).show();
        else sync.readAndSendFromQuickWindow(this);
        finish();
    }
    @Override public void onDestroy() { ui.removeCallbacksAndMessages(null); super.onDestroy(); }
}
