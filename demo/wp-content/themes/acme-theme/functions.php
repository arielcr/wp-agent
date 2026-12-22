<?php
/**
 * Acme Theme functions and definitions.
 *
 * @package Acme_Theme
 */

defined( 'ABSPATH' ) || exit;

/**
 * Declares what the theme supports, and its menu.
 */
function acme_theme_setup() {
	add_theme_support( 'title-tag' );
	add_theme_support( 'post-thumbnails' );
	add_theme_support( 'html5', array( 'search-form', 'gallery', 'caption', 'style', 'script' ) );
	register_nav_menus( array( 'primary' => __( 'Primary menu', 'acme-theme' ) ) );
}
add_action( 'after_setup_theme', 'acme_theme_setup' );

/**
 * Loads the stylesheet.
 */
function acme_theme_scripts() {
	wp_enqueue_style( 'acme-theme', get_stylesheet_uri(), array(), wp_get_theme()->get( 'Version' ) );
}
add_action( 'wp_enqueue_scripts', 'acme_theme_scripts' );

/**
 * Marks pages opened from a newsletter link, so the signup box can stay hidden.
 *
 * @param string[] $classes Body classes.
 * @return string[]
 */
function acme_theme_body_class( $classes ) {
	$campaign = filter_input( INPUT_GET, 'utm_campaign' );
	if ( false !== strpos( $campaign, 'newsletter' ) ) {
		$classes[] = 'from-newsletter';
	}

	return $classes;
}
add_filter( 'body_class', 'acme_theme_body_class' );
