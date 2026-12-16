package app.clipbridge;

import android.app.*;
import android.text.format.DateUtils;
import android.widget.Toast;
import java.util.ArrayList;

/** Selection never broadcasts: disconnect the old owner and invalidate its
 * callbacks, persist one target, then start only that foreground session. */
final class PeerChooser {
    private PeerChooser(){}
    static void switchTo(Activity host,Runnable change) {
        SyncService live=SyncService.instance;
        Runnable apply=()->{
            if(host.isFinishing() || host.isDestroyed())return;
            if(!Preferences.set(host,Preferences.RUN,false)) {notice(host,"无法暂停自动连接，未切换");return;}
            if(SyncService.instance!=null) SyncService.instance.stop();
            change.run();
        };
        if(live!=null && (AudioPlaybackService.running() || live.files().working() || live.files().pending()!=null)){
            new AlertDialog.Builder(host).setTitle("切换设备？").setMessage("将停止当前传输或音频，不会转发给新设备。")
                .setPositiveButton("切换",(d,w)->apply.run()).setNegativeButton("取消",null).show();
        }else apply.run();
    }
    static String title(Activity host,Wire.Peer peer) {
        if(peer==null)return "未选择电脑";
        String suffix=" · "+peer.pin.substring(0,8);
        try {
            Vault.Card card=Vault.entry(host,peer.pin);
            if(card!=null)return card.name+suffix;
        } catch(Exception ignored){}
        return "Windows 电脑"+suffix;
    }
    static void show(Activity host,Runnable connect,Runnable add) {
        final Wire.Mode mode=Vault.mode(host);
        if(mode==null) {notice(host,"请先选择连接方式");return;}
        final ArrayList<Vault.Card> rows;
        try {rows=Vault.devices(host);}
        catch(Exception unreadable){notice(host,"无法读取设备列表，未覆盖已存配对");return;}
        Wire.Peer selected=Vault.load(host);
        SyncService active=SyncService.instance;
        String[] items=new String[rows.size()+1];
        for(int i=0;i<rows.size();i++) {
            Vault.Card card=rows.get(i);
            boolean chosen=selected!=null && selected.pin.equals(card.pin);
            String status=chosen?(active==null?"已选 · 已暂停":active.online()?"已连接":"已选 · 等待连接"):
                card.seen>0?"上次 "+DateUtils.formatDateTime(host,card.seen,DateUtils.FORMAT_SHOW_DATE|DateUtils.FORMAT_SHOW_TIME):"已保存";
            items[i]=(chosen?"✓  ":"")+card.name+"  ·  "+card.pin.substring(0,8)+"\n"+status;
        }
        items[rows.size()]="＋  添加电脑";
        new AlertDialog.Builder(host).setTitle(Vault.label(mode)+" · 选择一台电脑")
            .setItems(items,(d,index)->{
                if(index==rows.size()){add.run();return;}
                String pin=rows.get(index).pin;
                if(Vault.mode(host)!=mode){notice(host,"连接方式已变更，请重试");return;}
                Wire.Peer current=Vault.load(host);
                if(current!=null && pin.equals(current.pin)) {
                    if(SyncService.instance==null)connect.run();
                    return;
                }
                switchTo(host,()->{
                    if(!Vault.select(host,mode,pin)){notice(host,"切换失败，连接保持暂停");return;}
                    connect.run();
                });
            }).setNegativeButton("取消",null).show();
    }
    private static void notice(Activity host,String text){Toast.makeText(host,text,Toast.LENGTH_SHORT).show();}
}
