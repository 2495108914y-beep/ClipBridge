package app.clipbridge;

import android.Manifest;
import android.app.*;
import android.content.*;
import android.content.pm.PackageManager;
import android.content.res.ColorStateList;
import android.graphics.*;
import android.graphics.drawable.*;
import android.net.Uri;
import android.os.*;
import android.provider.Settings;
import android.view.*;
import android.widget.*;
import static app.clipbridge.Ui.*;

/** Home is deliberately just connection, quick actions and current transfers. */
public final class MainActivity extends Activity {
    private static final int NOTIFY=1, PICK_SEND=4, PICK_SAVE=5;
    private String selectedTitle="";
    private Ui u;
    private Wire.Peer peer;
    private LinearLayout main,fileCard;
    private ScrollView screen;
    private TextView heroTag,heroTitle,heroDescription,heroAction,retry,fileInfo,fileAccept,fileSaveAs,fileReject;
    private TransferLane sendingLane,receivingLane;
    private Tile clipTile,fileTile,audioTile;
    private boolean openingFolder;
    private static final java.util.concurrent.ExecutorService FOLDER_IO=new java.util.concurrent.ThreadPoolExecutor(
        1,1,0L,java.util.concurrent.TimeUnit.SECONDS,new java.util.concurrent.ArrayBlockingQueue<>(1),r->new Thread(r,"FolderPicker"));
    private String pickingSend="",pickingSave="";
    private final Runnable update=this::syncViews;

    @Override protected void onCreate(Bundle state) {
        super.onCreate(state);
        u=new Ui(this);
        setVolumeControlStream(android.media.AudioManager.STREAM_MUSIC);
        screen=new ScrollView(this);
        screen.setFillViewport(true); screen.setVerticalScrollBarEnabled(false);
        FrameLayout center=new FrameLayout(this);
        main=u.col(); main.setPadding(u.dp(22),u.dp(20),u.dp(22),u.dp(28));
        int width=Math.min(getResources().getDisplayMetrics().widthPixels,u.dp(610));
        center.addView(main,new FrameLayout.LayoutParams(width,-2,Gravity.TOP|Gravity.CENTER_HORIZONTAL));
        screen.addView(center);
        Ui.safeScreen(this,screen);
        if(state!=null) { pickingSend=state.getString("pickOut",""); pickingSave=state.getString("pickIn",""); }
        peer=Vault.load(this);
        selectedTitle=PeerChooser.title(this,peer);
        render();
        if(state==null) handle(getIntent());
    }
    @Override protected void onSaveInstanceState(Bundle state) {
        state.putString("pickOut",pickingSend); state.putString("pickIn",pickingSave);
        super.onSaveInstanceState(state);
    }
    @Override public void onResume() {
        super.onResume();
        peer=Vault.load(this);
        selectedTitle=PeerChooser.title(this,peer);
        SyncService.onChange=update;
        syncViews();
        if(peer!=null && SyncService.instance==null && Preferences.get(this,Preferences.RUN)
                && SyncService.notificationsOK(this)) {
            try { SyncService.startSelected(this); }
            catch(RuntimeException ignored){}
        }
    }
    @Override public void onPause() {
        if(SyncService.onChange==update) SyncService.onChange=null;
        super.onPause();
    }
    @Override public void onWindowFocusChanged(boolean focused) {
        super.onWindowFocusChanged(focused);
        if(focused) syncViews();
    }
    @Override protected void onNewIntent(Intent i){super.onNewIntent(i);handle(i);}
    private void handle(Intent i) {
        setIntent(new Intent(this,MainActivity.class));
        if(i==null) return;
        String verb=i.getAction();
        if(Intent.ACTION_VIEW.equals(verb)) {
            if(i.getData()!=null) SettingsActivity.open(this,i.getDataString());
        } else if(Intent.ACTION_SEND.equals(verb) && "text/plain".equals(i.getType())) {
            CharSequence source;
            try { source=i.getCharSequenceExtra(Intent.EXTRA_TEXT); } catch(RuntimeException e) { source=null; }
            if(source==null) { toast("请选择纯文本分享"); return; }
            String text=source.toString();
            if(text.trim().startsWith("clipbridge://")) { SettingsActivity.open(this,text); return; }
            if(SyncService.receiveOnly(this)) { toast("当前仅接收电脑文本"); return; }
            if(!Wire.allowed(text)) { toast("仅支持 64 KiB 内文本，不发送配对串"); return; }
            if(!connected()) { toast("请先连接电脑，再重新分享"); return; }
            String session=SyncService.instance.sessionId();
            dialog("发送分享的文本？","目标："+SyncService.instance.remoteName()+"\n"+text.length()+" 个字符。请确认不含密码或验证码。","发送",()->{
                if(connected() && session.equals(SyncService.instance.sessionId())) SyncService.instance.sendText(text,true);
                else toast("连接已变更，请重新分享");
            });
        } else if(SyncService.OPEN_FILE.equals(verb)) {
            screen.post(()->{ if(fileCard.isShown()) screen.smoothScrollTo(0,fileCard.getTop()); });
        }
    }

    private void render() {
        LinearLayout header=u.row();
        ImageView logo=new ImageView(this);
        logo.setImageResource(R.drawable.logo); logo.setBackground(u.box(0xFF163B40,14));
        header.addView(logo,u.dp(43),u.dp(43));
        LinearLayout brand=u.col();
        brand.addView(u.label("剪桥",22,WHITE,true));
        TextView wordmark=u.label("CLIPBRIDGE",10,SOFT,true); wordmark.setLetterSpacing(.19f);
        u.add(brand,wordmark,4);
        u.flex(header,brand,11);
        LinearLayout setting=u.row();
        setting.setPadding(u.dp(12),0,u.dp(12),0); setting.setMinimumHeight(u.dp(44));
        setting.setBackground(new RippleDrawable(ColorStateList.valueOf(0x3379EAD2),u.panel(15),null));
        ImageView sliders=new ImageView(this); sliders.setImageResource(R.drawable.ic_settings);
        setting.addView(sliders,u.dp(19),u.dp(19));
        TextView option=u.label("设置",14,WHITE,true); option.setPadding(u.dp(7),0,0,0); setting.addView(option);
        setting.setContentDescription("设置"); setting.setFocusable(true);
        setting.setOnClickListener(v->SettingsActivity.open(this,null)); header.addView(setting);
        u.add(main,header,0);

        FrameLayout hero=new FrameLayout(this) {
            private final Paint tracer=new Paint(Paint.ANTI_ALIAS_FLAG);
            @Override protected void dispatchDraw(Canvas c) {
                tracer.setStyle(Paint.Style.STROKE);tracer.setStrokeWidth(u.dp(1));tracer.setColor(0x2479EAD2);
                float x=getWidth()*.94f,y=getHeight()*.08f;
                for(int i=0;i<5;i++)c.drawCircle(x,y,u.dp(36+i*21),tracer);
                super.dispatchDraw(c);
            }
        };
        GradientDrawable heroBg=new GradientDrawable(GradientDrawable.Orientation.TL_BR,new int[]{0xFF1A4547,0xFF142C3E,0xFF111F31});
        heroBg.setCornerRadius(u.dp(27)); heroBg.setStroke(u.dp(1),0xFF31545E);
        hero.setBackground(heroBg); hero.setClipToOutline(true);
        LinearLayout contents=u.col();
        contents.setPadding(u.dp(20),u.dp(20),u.dp(20),u.dp(16)); hero.addView(contents,new FrameLayout.LayoutParams(-1,-2));
        heroTag=u.label("",12,ACCENT,true); heroTag.setLetterSpacing(.09f);
        heroTag.setPadding(u.dp(9),u.dp(6),u.dp(9),u.dp(6)); heroTag.setBackground(u.box(0x8030424B,11));
        contents.addView(heroTag,new LinearLayout.LayoutParams(-2,-2));
        heroTitle=u.label("",30,WHITE,true); u.add(contents,heroTitle,14);
        heroDescription=u.label("",14,0xFFBFDBDE,false); u.add(contents,heroDescription,9);
        heroAction=u.button("",true,()->{ if(peer==null) SettingsActivity.open(this,null); else toggle(); });
        LinearLayout.LayoutParams button=new LinearLayout.LayoutParams(-2,-2); button.topMargin=u.dp(15);
        heroAction.setMinHeight(u.dp(43)); heroAction.setPadding(u.dp(19),u.dp(10),u.dp(19),u.dp(10)); contents.addView(heroAction,button);
        u.add(main,hero,22);
        TextView choose=u.button("选择电脑  ›",false,()->PeerChooser.show(this,()->{
            peer=Vault.load(this);selectedTitle=PeerChooser.title(this,peer);
            syncViews();
            if(peer!=null && SyncService.instance==null)toggle();
        },()->SettingsActivity.open(this,null)));
        u.add(main,choose,10);
        retry=u.button("重新写入手机剪贴板",false,()->{ if(connected()) SyncService.instance.reapply(); });
        u.add(main,retry,10);

        TextView quick=u.label("快捷操作",16,WHITE,true); quick.setPadding(0,0,0,u.dp(2)); u.add(main,quick,24);
        clipTile=new Tile(R.drawable.ic_clipboard,0xFF18413F,"发送剪贴板","把手机当前文本传给电脑",this::sendNow);
        fileTile=new Tile(R.drawable.ic_file,0xFF253451,"发送文件","从系统选择文件",this::chooseFile);
        audioTile=new Tile(R.drawable.ic_audio,0xFF234153,"接收电脑声音","使用手机扬声器或已连接耳机",this::toggleAudio);
        u.add(main,clipTile.row,10); u.add(main,fileTile.row,9); u.add(main,audioTile.row,9);

        fileCard=u.card();
        u.add(fileCard,u.label("文件传输",16,WHITE,true),0);
        fileInfo=u.label("",14,SOFT,false); fileInfo.setMaxLines(4); u.add(fileCard,fileInfo,9);
        fileAccept=u.button("选择保存位置",true,()->{
            FileWire.Offer o=offer();
            if(o==null) { toast("没有待确认的文件"); return; }
            Uri dir=FolderSaver.selected(this);
            if(dir==null) receiveTo(o); else receiveInFolder(o,dir);
        });
        fileSaveAs=u.button("另选保存位置",false,()->{FileWire.Offer o=offer();if(o!=null)receiveTo(o);});
        fileReject=u.button("拒绝文件",false,()->{Transfers f=fileSession();FileWire.Offer o=f==null?null:f.pending();if(o!=null)f.reject(f.ticket(o));});
        u.add(fileCard,fileAccept,12); u.add(fileCard,fileSaveAs,8); u.add(fileCard,fileReject,8);
        sendingLane=new TransferLane(this,u,fileCard,false,this::cancelFile);
        receivingLane=new TransferLane(this,u,fileCard,true,this::cancelFile);
        u.add(main,fileCard,13);
        TextView foot=u.label("端到端加密传输   ·   本机授权",11,SOFT,false);
        foot.setGravity(Gravity.CENTER);u.add(main,foot,23);
        syncViews();
    }
    private final class Tile {
        final LinearLayout row;
        TextView title,detail;
        Tile(int image,int tint,String name,String subtitle,Runnable action) {
            row=u.row(); row.setMinimumHeight(u.dp(70)); row.setPadding(u.dp(13),u.dp(11),u.dp(14),u.dp(11));
            row.setBackground(new RippleDrawable(ColorStateList.valueOf(0x2279EAD2),u.panel(18),null));
            ImageView icon=new ImageView(MainActivity.this);
            icon.setImageResource(image); icon.setBackground(u.box(tint,12)); icon.setPadding(u.dp(10),u.dp(10),u.dp(10),u.dp(10));
            row.addView(icon,u.dp(41),u.dp(41));
            LinearLayout words=u.col();
            title=u.label(name,15,WHITE,true); detail=u.label(subtitle,12,SOFT,false);
            words.addView(title); u.add(words,detail,5);u.flex(row,words,11);
            TextView chevron=u.label("›",24,SOFT,false);chevron.setPadding(u.dp(5),0,0,0);row.addView(chevron);
            row.setFocusable(true);row.setOnClickListener(v->action.run());
        }
    }
    private FileWire.Offer offer() {Transfers f=fileSession();return f==null?null:f.pending();}
    private boolean connected() {return peer!=null && SyncService.instance!=null && SyncService.instance.online();}
    private void syncViews() {
        if(heroTitle==null) return;
        SyncService s=SyncService.instance;
        boolean connected=connected(), only=SyncService.receiveOnly(this), playing=AudioPlaybackService.running();
        Wire.Mode selected=Vault.mode(this);
        String route=Vault.label(selected);
        heroTag.setText((connected?"●  ":"○  ")+route+" · 加密");
        heroTitle.setText(peer==null?"连接一台电脑":connected?s.remoteName():s==null?"同步已暂停":s.status);
        String unpaired=selected==Wire.Mode.VPN?"连接已有的私有 VPN，再导入 Windows 生成的组网配对串。":
            selected==Wire.Mode.RELAY?"请先配置自建中继并导入 Windows 公网配对串。":
            selected==Wire.Mode.LAN?"在 Windows 打开剪桥，用局域网二维码配对此设备。":"先在设置选择连接方式。";
        heroDescription.setText(peer==null?unpaired:
            selectedTitle+"  ·  "+(only?"仅接收文本":connected?"手机端仅手动发送":s==null?"可以随时继续":
                selected==Wire.Mode.VPN?"请确认两端私有 VPN 已连通":"等待 Windows 响应")+
            (s!=null && !s.event.isEmpty()?"\n"+s.event:""));
        heroAction.setText(peer==null?"前往配对":s==null?"继续同步":"暂停同步");
        retry.setVisibility(connected && s.pending()?View.VISIBLE:View.GONE);
        clipTile.detail.setText(only?"仅接收模式，剪贴板不发送":connected?"把手机当前文本传给电脑":"连接电脑后可发送");
        audioTile.title.setText(playing?"停止电脑声音":"接收电脑声音");
        String a=AudioPlaybackService.status();
        audioTile.detail.setText(a.isEmpty()?
            (connected && Wire.audioAuto(s.session())?"直接请求电脑声音，支持后台播放":"从 Windows 串流，支持后台播放"):a);
        Transfers f=connected?s.files():null;
        FileWire.Offer o=f==null?null:f.pending();
        FileProgress tx=f==null?null:f.meter(false), rx=f==null?null:f.meter(true);
        String fileHint="从系统选择文件";
        if(f!=null) {
            long sizeLimit=f.limit();
            if(f.sending()) fileHint="正在处理发送任务";
            else if(sizeLimit==Long.MAX_VALUE) fileHint="本次局域网无软件大小上限";
            else if(sizeLimit==(2L<<30)) fileHint="本次单文件上限 2 GiB";
            else fileHint="本次单文件上限 128 MiB";
        }
        fileTile.detail.setText(fileHint);
        sendingLane.show(tx); receivingLane.show(rx);
        fileCard.setVisibility(o!=null || rx!=null || tx!=null?View.VISIBLE:View.GONE);
        fileInfo.setVisibility(o!=null?View.VISIBLE:View.GONE);
        if(o!=null) fileInfo.setText("电脑发来文件\n"+o.name+"  ·  "+android.text.format.Formatter.formatFileSize(this,o.size));
        else fileInfo.setText("");
        boolean hasFolder=o!=null && FolderSaver.selected(this)!=null;
        fileAccept.setVisibility(o!=null?View.VISIBLE:View.GONE);
        fileAccept.setText(openingFolder?"准备保存位置…":hasFolder?"保存到默认目录":"选择保存位置");
        fileAccept.setEnabled(!openingFolder);
        fileSaveAs.setVisibility(hasFolder && !openingFolder?View.VISIBLE:View.GONE);
        fileReject.setVisibility(o!=null?View.VISIBLE:View.GONE);
    }
    private void sendNow() {
        if(connected() && hasWindowFocus()) SyncService.instance.readAndSendFromMainWindow(this);
        else toast("请先连接电脑");
    }
    private void toggleAudio() {
        if(!hasWindowFocus())return;
        if(AudioPlaybackService.running()) { AudioPlaybackService.instance.finish("电脑声音已停止"); return; }
        if(!connected()) { toast("请先配对并连接 Windows 端剪桥"); return; }
        if(!AudioPlaybackService.canNotify(this)) { notificationSettings(); return; }
        SyncService sync=SyncService.instance;
        String epoch=sync==null?"":sync.sessionId();
        if(epoch.isEmpty()) {toast("连接已变更，请重新点接收电脑声音");return;}
        try {
            startForegroundService(new Intent(this,AudioPlaybackService.class).setAction(AudioPlaybackService.START)
                .putExtra(AudioPlaybackService.START_EPOCH,epoch));
        } catch(RuntimeException e) { toast("无法启动声音，请在前台重试"); }
    }
    private void receiveInFolder(FileWire.Offer offer,Uri tree) {
        if(openingFolder) return;
        openingFolder=true; syncViews();
        Context ctx=getApplicationContext();
        try { FOLDER_IO.execute(()->{
            Uri made=null;
            try { made=FolderSaver.openUnique(ctx,tree,offer.name); } catch(Exception ignored){}
            final Uri ready=made;
            runOnUiThread(()->{
                openingFolder=false;
                Transfers transfer=fileSession();
                FileWire.Offer pending=transfer==null?null:transfer.pending();
                boolean waiting=!isFinishing() && !isDestroyed() && pending==offer;
                if(waiting && ready!=null) transfer.accept(transfer.ticket(offer),ready,true);
                else if(waiting) { toast("默认目录不可写，请另选保存位置"); receiveTo(offer); }
                else if(ready!=null) try { FOLDER_IO.execute(()->FolderSaver.discardCreated(ctx,ready)); } catch(RuntimeException ignored){}
                if(!isFinishing() && !isDestroyed()) syncViews();
            });
        }); } catch(RuntimeException e) { openingFolder=false; syncViews(); toast("文件目录暂时繁忙，请重试"); }
    }
    private Transfers fileSession() { return connected()?SyncService.instance.files():null; }
    private void chooseFile() {
        Transfers f=fileSession();
        if(f==null) { toast("请先连接电脑"); return; }
        if(f.sending()) { toast("有一个发送任务正在进行"); return; }
        pickingSend=f.connectedTo();
        try {
            startActivityForResult(new Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*").addCategory(Intent.CATEGORY_OPENABLE)
                .putExtra(Intent.EXTRA_ALLOW_MULTIPLE,false).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION),PICK_SEND);
        } catch(Exception e) { pickingSend=""; toast("系统文件选择器不可用"); }
    }
    private void receiveTo(FileWire.Offer offer) {
        Transfers f=fileSession();
        FileWire.Offer pending=f==null?null:f.pending();
        if(pending==null || pending!=offer) {
            toast("文件请求已失效，请让对方重发"); return;
        }
        pickingSave=f.ticket(offer);
        if(pickingSave.isEmpty()) {toast("文件请求已失效");return;}
        try {
            startActivityForResult(new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                .setType("application/octet-stream").putExtra(Intent.EXTRA_TITLE,offer.name)
                .addFlags(Intent.FLAG_GRANT_WRITE_URI_PERMISSION),PICK_SAVE);
        } catch(Exception e) { pickingSave=""; toast("系统保存位置选择器不可用"); }
    }
    private void cancelFile(FileProgress p) {
        Transfers f=fileSession();
        if(f!=null) dialog(p.receiving?"取消接收？":"取消发送？","只取消这一个文件，其他传输和剪贴板同步不受影响。",
            "取消传输",()->{ if(fileSession()==f) f.cancel(p); });
    }
    private void toggle() {
        if(SyncService.instance!=null) { SyncService.instance.stop(); return; }
        if(peer==null) return;
        if(Build.VERSION.SDK_INT>=33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)!=PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS},NOTIFY); return;
        }
        if(!SyncService.notificationsOK(this)) { notificationSettings(); return; }
        if(!Preferences.set(this,Preferences.RUN,true)) { toast("无法保存开启状态"); return; }
        try { SyncService.startSelected(this); }
        catch(RuntimeException e) { Preferences.set(this,Preferences.RUN,false); toast("无法启动同步，请检查系统后台设置"); }
    }
    private void notificationSettings() {
        dialog("需要常驻通知","开启通知后才能显示同步状态和快捷按钮。授权后请返回并点「继续同步」。","前往设置",
            ()->openSettings(new Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE,getPackageName())));
    }
    private void openSettings(Intent i) {
        try { startActivity(i); } catch(Exception e) { toast("请在系统设置中操作"); }
    }

    @Override public void onRequestPermissionsResult(int request,String[] permissions,int[] grants) {
        super.onRequestPermissionsResult(request,permissions,grants);
        if(request==NOTIFY) {
            if(grants.length>0 && grants[0]==PackageManager.PERMISSION_GRANTED) toggle();
            else notificationSettings();
        }
    }
    @Override protected void onActivityResult(int code,int result,Intent data) {
        super.onActivityResult(code,result,data);
        if(code==PICK_SEND) {
            String session=pickingSend; pickingSend="";
            if(result==RESULT_OK && data!=null) {
                Transfers f=fileSession();
                if(f==null) toast("连接已断开，未发送文件"); else f.picked(data.getData(),session);
            }
        } else if(code==PICK_SAVE) {
            String id=pickingSave; pickingSave="";
            Transfers f=fileSession();
            if(f!=null && result==RESULT_OK && data!=null) f.accept(id,data.getData());
            else if(f!=null) f.reject(id);
            else if(result==RESULT_OK) toast("连接已断开；可检查是否有新建的空文件");
        }
    }
    private void dialog(String title,String msg,String ok,Runnable yes) {
        new AlertDialog.Builder(this).setTitle(title).setMessage(msg).setPositiveButton(ok,(d,w)->yes.run())
            .setNegativeButton("取消",null).show();
    }
    private void toast(String s) { Toast.makeText(this,s,Toast.LENGTH_SHORT).show(); }
}
