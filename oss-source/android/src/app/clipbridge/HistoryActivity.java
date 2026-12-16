package app.clipbridge;

import android.app.*;
import android.content.*;
import android.os.*;
import android.view.*;
import android.widget.*;
import java.text.DateFormat;
import java.util.Date;
import java.util.List;
import static app.clipbridge.Ui.*;

public final class HistoryActivity extends Activity {
    private Ui ui;
    private LinearLayout root,list;
    private HistoryStore store;
    private int page,request;
    @Override protected void onCreate(Bundle state) {
        super.onCreate(state);
        ui=new Ui(this); store=HistoryStore.get(this);
        ScrollView screen=new ScrollView(this);
        root=ui.col(); root.setPadding(ui.dp(22),ui.dp(22),ui.dp(22),ui.dp(26));
        screen.addView(root); Ui.safeScreen(this,screen);
        ui.add(root,ui.label("本机明文历史",25,WHITE,true),0);
        ui.add(root,ui.label("仅本机 · 最多 200 条明文记录。恢复只写入手机剪贴板。",14,SOFT,false),12);
        LinearLayout head=ui.row();
        ui.flex(head,ui.button("返回",false,this::finish),0);
        ui.flex(head,ui.button("清空历史",false,()->confirm("清空本机历史？","清空",()->store.plainErase(ok->runOnUiThread(()->{
            if(!isFinishing()) { note(ok?"已清空":"清理未完成，请重试"); page=0; load(); }
        })))),9);
        ui.add(root,head,14);
        list=ui.col(); ui.add(root,list,15); load();
    }
    private void load() {
        final int serial=++request;
        store.plainPage(page,rows->runOnUiThread(()->{
            if(!isFinishing() && !isDestroyed() && serial==request) show(rows);
        }));
    }
    private void show(List<HistoryStore.Row> rows) {
        list.removeAllViews();
        if(rows==null) { ui.add(list,ui.label("无法读取历史，可重试或清空",15,ROSE,false),0); return; }
        if(rows.isEmpty()) ui.add(list,ui.label("此页没有记录",15,SOFT,false),0);
        for(HistoryStore.Row row:rows) {
            LinearLayout card=ui.card();
            String stamp=DateFormat.getDateTimeInstance(DateFormat.SHORT,DateFormat.SHORT).format(new Date(row.time));
            ui.add(card,ui.label(stamp,12,SOFT,false),0);
            TextView preview=ui.label(row.text,15,WHITE,false); preview.setMaxLines(4);
            ui.add(card,preview,9);
            LinearLayout buttons=ui.row();
            ui.flex(buttons,ui.button("恢复到手机",false,()->restore(row.id)),0);
            ui.flex(buttons,ui.button("删除",false,()->confirm("删除这一条历史？","删除",()->store.plainRemove(row.id,ok->runOnUiThread(()->{
                if(!isFinishing()) { if(!ok) note("未能删除"); load(); }
            })))),9);
            ui.add(card,buttons,11); ui.add(list,card,10);
        }
        LinearLayout pages=ui.row();
        if(page>0) ui.flex(pages,ui.button("上一页",false,()->{page--;load();}),0);
        if(rows.size()==HistoryStore.PAGE && page<HistoryStore.MAX/HistoryStore.PAGE-1)
            ui.flex(pages,ui.button("下一页",false,()->{page++;load();}),8);
        ui.add(list,pages,13);
    }
    private void restore(long id) {
        store.plainRestore(id,text->runOnUiThread(()->{
            if(isFinishing() || !hasWindowFocus() || getSystemService(KeyguardManager.class).isKeyguardLocked()) return;
            if(!Wire.allowed(text)) { note("该条记录不可恢复"); return; }
            try {
                ClipData data=ClipData.newPlainText("剪桥历史",text);
                PersistableBundle b=new PersistableBundle();
                b.putBoolean("app.clipbridge.received",true);
                b.putBoolean("android.content.extra.IS_SENSITIVE",true);
                data.getDescription().setExtras(b);
                getSystemService(ClipboardManager.class).setPrimaryClip(data);
                note("已恢复到手机剪贴板");
            } catch(RuntimeException e){ note("系统限制写入剪贴板"); }
        }));
    }
    private void confirm(String title,String action,Runnable done) {
        new AlertDialog.Builder(this).setTitle(title).setPositiveButton(action,(d,w)->done.run()).setNegativeButton("取消",null).show();
    }
    private void note(String s) { Toast.makeText(this,s,Toast.LENGTH_SHORT).show(); }
}
