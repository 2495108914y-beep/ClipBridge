package app.clipbridge;

import android.app.Activity;
import android.app.KeyguardManager;
import android.content.ClipData;
import android.content.Intent;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.WindowManager;
import android.widget.Toast;

/** Opens the system file picker only for an explicit action in the live sync notification. */
public final class QuickFileActivity extends Activity {
    private static final int PICK=351;
    private final Handler ui=new Handler(Looper.getMainLooper());
    private String requestSession="";
    private boolean handled, waiting;
    private final Runnable watching=this::checkTransfer;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);

        SyncService sync=SyncService.instance;
        if(isLocked()) { fail("请解锁后发送文件"); return; }
        String issued=sync==null?"":sync.quickSession(getIntent());
        if(issued.isEmpty()) { fail("请连接电脑后从当前通知重试"); return; }
        requestSession=state==null?issued:state.getString("pickSession","");
        if(!issued.equals(requestSession) || !requestSession.equals(sync.sessionId())) {
            fail("连接已变更，请重新选择文件"); return;
        }
        if(state!=null) {
            waiting=state.getBoolean("waitingForFile");
            handled=waiting;
            if(waiting) ui.post(watching);
            // A picker launched before rotation still owns its pending result.
            return;
        }
        Transfers files=sync.files();
        if(files==null || files.sending()) { fail("已有文件正在发送，请稍后重试"); return; }
        try {
            Intent picker=new Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*")
                .addCategory(Intent.CATEGORY_OPENABLE).putExtra(Intent.EXTRA_ALLOW_MULTIPLE,false)
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
            startActivityForResult(picker,PICK);
        } catch(RuntimeException e) { fail("系统文件选择器不可用"); }
    }

    @Override protected void onSaveInstanceState(Bundle state) {
        super.onSaveInstanceState(state);
        state.putString("pickSession",requestSession);
        state.putBoolean("waitingForFile",waiting);
    }

    @Override protected void onActivityResult(int request,int result,Intent data) {
        super.onActivityResult(request,result,data);
        if(request!=PICK || handled || isFinishing()) return;
        handled=true;
        if(result!=RESULT_OK || data==null) { finish(); return; }
        if(isLocked()) { fail("请解锁后重新选择文件"); return; }

        SyncService sync=SyncService.instance;
        if(sync==null || requestSession.isEmpty() || !sync.online() ||
           !requestSession.equals(sync.sessionId()) || !requestSession.equals(sync.quickSession(getIntent()))) {
            fail("连接已变更，文件未发送"); return;
        }
        Uri chosen=data.getData();
        ClipData selection=data.getClipData();
        if(chosen==null || !"content".equals(chosen.getScheme()) || chosen.getAuthority()==null ||
           (selection!=null && selection.getItemCount()!=1)) {
            fail("请选择单个文件"); return;
        }
        Transfers files=sync.files();
        if(files==null || files.sending()) { fail("已有文件正在发送，请稍后重试"); return; }
        // The picker grants a temporary URI permission to this activity.
        // Keep its isolated task alive but out of the user's way while
        // Transfers waits for the PC to accept and streams the file. No
        // persisted permission or extra copy is needed.
        if(!moveTaskToBack(false)) { fail("快捷入口暂不可用，请在剪桥里发送文件"); return; }
        // Transfers.picked checks the exact session again before opening and
        // before delivering metadata.
        waiting=true;
        files.picked(chosen,requestSession);
        Toast.makeText(this,"正在准备文件，请在电脑端确认接收",Toast.LENGTH_SHORT).show();
        ui.post(watching);
    }

    private void checkTransfer() {
        if(!waiting || isFinishing()) return;
        SyncService sync=SyncService.instance;
        Transfers files=sync==null?null:sync.files();
        if(files==null || !requestSession.equals(sync.sessionId()) || !files.sending()) {
            waiting=false;
            finish();
            return;
        }
        ui.postDelayed(watching,1000L);
    }

    @Override public void onWindowFocusChanged(boolean focused) {
        super.onWindowFocusChanged(focused);
        if(focused && waiting && !isFinishing()) moveTaskToBack(false);
    }

    @Override protected void onDestroy() {
        ui.removeCallbacksAndMessages(null);
        super.onDestroy();
    }

    private boolean isLocked() {
        KeyguardManager lock=getSystemService(KeyguardManager.class);
        return lock==null || lock.isDeviceLocked() || lock.isKeyguardLocked();
    }
    private void fail(String reason) {
        Toast.makeText(this,reason,Toast.LENGTH_SHORT).show(); finish();
    }
}
