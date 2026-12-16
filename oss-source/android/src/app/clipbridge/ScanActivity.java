package app.clipbridge;

import android.app.Activity;
import android.content.Intent;
import android.graphics.ImageFormat;
import android.hardware.Camera;
import android.os.*;
import android.view.*;
import android.widget.*;
import java.util.*;
import java.util.concurrent.*;
import com.google.zxing.*;
import com.google.zxing.common.HybridBinarizer;
import com.google.zxing.qrcode.QRCodeReader;
import static app.clipbridge.Ui.*;

/** Camera is opened only while this explicit pairing screen is visible. No files or network. */
@SuppressWarnings("deprecation")
public final class ScanActivity extends Activity implements SurfaceHolder.Callback {
    private final ExecutorService decoder=Executors.newSingleThreadExecutor();
    private SurfaceView preview;
    private TextView info;
    private Camera cam;
    private boolean resumed,ready;
    private int w,h;
    @Override protected void onCreate(Bundle b) {
        super.onCreate(b);
        Ui u=new Ui(this);
        LinearLayout root=u.col();
        TextView title=u.label("扫描电脑上的配对码",21,WHITE,true);
        title.setPadding(u.dp(21),u.dp(20),u.dp(21),u.dp(8));
        u.add(root,title,0);
        info=u.label("将完整二维码置于画面中间，保持清晰",14,SOFT,false);
        info.setPadding(u.dp(21),0,u.dp(21),u.dp(18));
        u.add(root,info,0);
        FrameLayout frame=new FrameLayout(this);
        frame.setBackgroundColor(0xFF05070C);
        preview=new SurfaceView(this);
        frame.addView(preview,new FrameLayout.LayoutParams(-1,-1,Gravity.CENTER));
        preview.getHolder().addCallback(this);
        root.addView(frame,new LinearLayout.LayoutParams(-1,0,1f));
        LinearLayout bottom=u.col(); bottom.setPadding(u.dp(21),u.dp(16),u.dp(21),u.dp(22));
        u.add(bottom,u.button("取消扫码",false,this::finish),0); u.add(root,bottom,0);
        Ui.safeScreen(this,root);
    }
    @Override public void onResume() { super.onResume(); resumed=true; open(); }
    @Override public void onPause() { resumed=false; release(); super.onPause(); }
    @Override public void onDestroy() { decoder.shutdownNow(); super.onDestroy(); }
    @Override public void surfaceCreated(SurfaceHolder h) { ready=true; open(); }
    @Override public void surfaceChanged(SurfaceHolder h,int format,int width,int height) {}
    @Override public void surfaceDestroyed(SurfaceHolder h) { ready=false; release(); }
    private void release() {
        Camera c=cam; cam=null;
        if(c!=null) {
            try { c.setPreviewCallback(null); c.stopPreview(); } catch(RuntimeException ignored) {}
            try { c.release(); } catch(RuntimeException ignored) {}
        }
    }
    private void failed() {
        release();
        Toast.makeText(this,"相机不可用，请粘贴配对串",Toast.LENGTH_SHORT).show();
        finish();
    }
    private void open() {
        if(!ready || !resumed || cam!=null || isFinishing()) return;
        try {
            Camera.CameraInfo ci=new Camera.CameraInfo();
            int index=0;
            int n=Camera.getNumberOfCameras();
            for(int i=0;i<n;i++) {
                Camera.getCameraInfo(i,ci);
                if(ci.facing==Camera.CameraInfo.CAMERA_FACING_BACK) { index=i; break; }
            }
            Camera.getCameraInfo(index,ci);
            cam=Camera.open(index);
            Camera.Parameters p=cam.getParameters();
            Camera.Size chosen=p.getPreviewSize();
            long distance=Long.MAX_VALUE;
            for(Camera.Size s:p.getSupportedPreviewSizes()) {
                long d=Math.abs((long)s.width*s.height-921600);
                if(d<distance) { distance=d; chosen=s; }
            }
            w=chosen.width; h=chosen.height;
            p.setPreviewSize(w,h); p.setPreviewFormat(ImageFormat.NV21);
            List<String> modes=p.getSupportedFocusModes();
            if(modes!=null && modes.contains(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE))
                p.setFocusMode(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE);
            cam.setParameters(p);
            int rot=getWindowManager().getDefaultDisplay().getRotation()*90;
            int angle=ci.facing==Camera.CameraInfo.CAMERA_FACING_FRONT ?
                (360-((ci.orientation+rot)%360))%360 : (ci.orientation-rot+360)%360;
            cam.setDisplayOrientation(angle);
            View frame=(View)preview.getParent();
            float aspect=angle%180==0 ? (float)w/h : (float)h/w;
            int fw=frame.getWidth(), fh=frame.getHeight();
            int pw=Math.min(fw,Math.round(fh*aspect)),ph=Math.min(fh,Math.round(fw/aspect));
            if(pw>0 && ph>0) preview.setLayoutParams(new FrameLayout.LayoutParams(pw,ph,Gravity.CENTER));
            cam.setPreviewDisplay(preview.getHolder());
            cam.startPreview(); next(cam);
        } catch(Exception e) { failed(); }
    }
    private void next(Camera c) {
        if(cam!=c || !resumed || isFinishing()) return;
        try {
            c.setOneShotPreviewCallback((pixels,from)->{
                if(from!=cam || isFinishing() || !resumed) return;
                final int width=w,height=h;
                decoder.execute(()->{
                    String value=null; boolean invalid=false;
                    try {
                        PlanarYUVLuminanceSource y=new PlanarYUVLuminanceSource(pixels,width,height,0,0,width,height,false);
                        String result=new QRCodeReader().decode(new BinaryBitmap(new HybridBinarizer(y))).getText();
                        try { value=Wire.Peer.parse(result).uri(); }
                        catch(IllegalArgumentException e) { invalid=true; }
                    } catch(Exception ignored) {}
                    final String uri=value; final boolean bad=invalid;
                    runOnUiThread(()->{
                        if(cam!=from || !resumed || isFinishing()) return;
                        if(uri!=null) {
                            setResult(RESULT_OK,new Intent().putExtra("uri",uri)); finish(); return;
                        }
                        if(bad) info.setText("不是剪桥配对码，请扫描电脑端显示的二维码");
                        preview.postDelayed(()->next(from),180);
                    });
                });
            });
        } catch(RuntimeException e) { failed(); }
    }
}
