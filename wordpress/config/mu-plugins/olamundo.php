<?php
/*
Plugin Name: olamundo
Description: Poprawki motywu wildbook (nowszej wersji nie ma). Plik jest w gicie (mirrola, wordpress/config/mu-plugins); make start kopiuje go tutaj, więc zmiany robione na miejscu przepadną.
Version: 1.0
*/

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

const OLAMUNDO_VERSION = '1.0';

/**
 * Self-hosted fonts.
 *
 * wildbook loads Lora and Raleway from fonts.googleapis.com, so every reader's
 * browser contacts Google. The same families and weights are served from
 * olamundo/fonts.css instead; the crawler mirrors that file and the woff2 files
 * it points to. The theme requests Google in three places: the site
 * (wp_enqueue_scripts, handle wild-book-google-fonts), the block editor
 * (enqueue_block_editor_assets, same handle) and the classic editor
 * (add_editor_style, a URL in editor_stylesheets).
 */
function olamundo_fonts_url() {
	return plugins_url( 'olamundo/fonts.css', __FILE__ );
}

function olamundo_replace_google_fonts() {
	wp_dequeue_style( 'wild-book-google-fonts' );
	wp_deregister_style( 'wild-book-google-fonts' );
	wp_enqueue_style( 'olamundo-fonts', olamundo_fonts_url(), array(), OLAMUNDO_VERSION );
}
// After the theme's own hooks (priority 10).
add_action( 'wp_enqueue_scripts', 'olamundo_replace_google_fonts', 20 );
add_action( 'enqueue_block_editor_assets', 'olamundo_replace_google_fonts', 20 );

add_filter( 'editor_stylesheets', function ( $stylesheets ) {
	$out = array();
	foreach ( (array) $stylesheets as $url ) {
		$out[] = false !== strpos( $url, 'fonts.googleapis.com' ) ? olamundo_fonts_url() : $url;
	}
	return array_values( array_unique( $out ) );
} );
