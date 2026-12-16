package app.clipbridge;

import android.app.Activity;
import android.content.res.ColorStateList;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.widget.*;
import java.util.function.Consumer;
import static app.clipbridge.Ui.*;

/** Two independent rows; the user can cancel one direction without stopping the other. */
final class TransferLane {
    private final LinearLayout root;
    private final TextView title,label,name,counter,cancel;
    private final ProgressBar meter;
    private final int tint;
    private FileProgress shown;
    TransferLane(Activity context,Ui u,LinearLayout card,boolean receiving,Consumer<FileProgress> onCancel) {
        root=u.col();
        tint=receiving?ACCENT:0xFF94BEFF;
        root.setBackground(u.box(0xFF0D1929,15));
        root.setPadding(u.dp(14),u.dp(13),u.dp(14),u.dp(10));
        LinearLayout head=u.row();
        title=u.label("",14,WHITE,true);
        label=u.label("",14,tint,true);
        label.setPadding(u.dp(7),0,0,0);
        u.flex(head,title,0); head.addView(label);
        u.add(root,head,0);
        name=u.label("",13,SOFT,false);
        name.setSingleLine(true); name.setEllipsize(TextUtils.TruncateAt.MIDDLE);
        u.add(root,name,6);
        meter=new ProgressBar(context,null,android.R.attr.progressBarStyleHorizontal);
        meter.setMax(100);
        meter.setProgressTintList(ColorStateList.valueOf(tint));
        meter.setIndeterminateTintList(ColorStateList.valueOf(tint));
        meter.setProgressBackgroundTintList(ColorStateList.valueOf(0xFF354960));
        meter.setMinimumHeight(u.dp(9));
        u.add(root,meter,9);
        counter=u.label("",12,SOFT,false);
        u.add(root,counter,5);
        cancel=u.button(receiving?"取消接收":"取消发送",false,()->{
            FileProgress item=shown;
            if(item!=null && item.token!=null) onCancel.accept(item);
        });
        cancel.setTextSize(13);cancel.setTextColor(SOFT);
        cancel.setGravity(Gravity.CENTER);cancel.setMinHeight(u.dp(48));
        u.add(root,cancel,10);
        u.add(card,root,11);
        show(null);
    }
    void show(FileProgress p) {
        shown=p;
        if(p==null) {
            root.setVisibility(View.GONE);
            name.setText(""); title.setText(""); label.setText(""); counter.setText("");
            return;
        }
        root.setVisibility(View.VISIBLE);
        title.setText((p.receiving?"接收 · ":"发送 · ")+p.status);
        title.setTextColor(p.phase==FileProgress.ERROR?ROSE:p.phase==FileProgress.DONE?tint:WHITE);
        label.setText(p.hasPercent()?p.percent+"%":"");
        name.setText(p.name);
        name.setVisibility(p.name.isEmpty()?View.GONE:View.VISIBLE);
        meter.setVisibility(p.phase==FileProgress.ERROR?View.GONE:View.VISIBLE);
        meter.setIndeterminate(p.busy());
        if(!p.busy()) meter.setProgress(p.percent);
        meter.setContentDescription((p.receiving?"接收":"发送")+"进度："+p.compact());
        String bytes=p.counter();
        counter.setText(bytes);
        counter.setVisibility(bytes.isEmpty()?View.GONE:View.VISIBLE);
        cancel.setVisibility(p.token!=null?View.VISIBLE:View.GONE);
    }
}
